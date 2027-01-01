/** Browser regressions with controlled ledger responses; never touches a real ledger. */
import assert from 'node:assert/strict';
import { createServer } from 'vite';
import puppeteer, { type Page } from 'puppeteer-core';
import { findChrome } from './chrome';
import type { MintRequest, PourRecord } from '../app/pour/record';

const server = await createServer({ server: { port: 5201, strictPort: true }, logLevel: 'error' });
let browser: Awaited<ReturnType<typeof puppeteer.launch>> | undefined;
const pause = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));
const button = async (page: Page, text: string) => {
  const handles = await page.$$('button');
  for (const handle of handles) {
    if ((await handle.evaluate((el) => el.textContent ?? '')).includes(text)) return handle;
    await handle.dispose();
  }
  throw new Error(`Button not found: ${text}`);
};
const click = async (page: Page, text: string) => { const el = await button(page, text); await el.click(); await el.dispose(); };
const waitText = (page: Page, text: string) => page.waitForFunction((t) => (document.body.textContent ?? '').includes(t), {}, text);
const waitSettled = (page: Page) => page.waitForFunction(() => [...document.querySelectorAll('button')].some((b) => b.textContent?.includes('Complete disbursement') && !b.disabled));
const drops = (page: Page) => page.evaluate(() => Number((document.body.textContent ?? '').match(/(\d+) drops/)?.[1]));

declare global {
  interface Window {
    orientationTrace: {
      permissions: boolean[];
      listeners: number;
      finish?: () => void;
    };
  }
}

try {
  await server.listen();
  browser = await puppeteer.launch({ executablePath: await findChrome(), args: ['--no-sandbox', '--enable-unsafe-swiftshader'] });
  for (const mode of ['unsupported', 'direct', 'granted', 'denied', 'rejected'] as const) {
    const page = await browser.newPage();
    await page.setViewport({ width: 390, height: 900, isMobile: true, hasTouch: true });
    await page.emulateMediaFeatures([{ name: 'prefers-reduced-motion', value: 'reduce' }]);
    const errors: string[] = [];
    page.on('pageerror', (err) => errors.push(String(err)));
    await page.evaluateOnNewDocument((mode) => {
      const trace: Window['orientationTrace'] = { permissions: [], listeners: 0 };
      window.orientationTrace = trace;
      Object.defineProperty(window, 'DeviceOrientationEvent', {
        configurable: true,
        value: mode === 'unsupported' ? undefined : mode === 'direct' ? class {} : class {
          static requestPermission() {
            trace.permissions.push(navigator.userActivation.isActive);
            return new Promise<string>((resolve, reject) => {
              trace.finish = () => {
                if (mode === 'rejected') reject(new Error('Sensor unavailable'));
                else resolve(mode);
              };
            });
          }
        },
      });
      const add = window.addEventListener;
      const remove = window.removeEventListener;
      window.addEventListener = function(type, ...args) {
        if (type === 'deviceorientation') trace.listeners++;
        return add.call(this, type, ...args);
      };
      window.removeEventListener = function(type, ...args) {
        if (type === 'deviceorientation') trace.listeners--;
        return remove.call(this, type, ...args);
      };
    }, mode);
    await page.setRequestInterception(true);
    page.on('request', (request) => {
      const path = new URL(request.url()).pathname;
      void (path.startsWith('/api/')
        ? request.respond({ status: 200, contentType: 'application/json', body: path === '/api/config' ? '{"maxTierIndex":0}' : '{"records":[],"summary":{"count":0,"totalCents":0}}' })
        : request.continue()).catch((err) => errors.push(String(err)));
    });
    await page.goto('http://localhost:5201/', { waitUntil: 'domcontentloaded' });
    const skip = await page.waitForSelector('.mp-skip');
    assert.deepEqual(await page.evaluate(() => window.orientationTrace.permissions), [], 'load prompted for tilt');
    await skip!.tap();
    await page.waitForSelector('.mp-skip', { hidden: true });
    assert.deepEqual(await page.evaluate(() => window.orientationTrace.permissions), [], 'Skip intro prompted for tilt');
    await click(page, 'The collection');
    await click(page, 'The ceremony');
    assert.deepEqual(await page.evaluate(() => window.orientationTrace.permissions), [], 'navigation prompted for tilt');

    const pourByTouch = async () => {
      const vessel = await page.waitForSelector('[aria-label="Hold to pour"][aria-disabled="false"]', { visible: true });
      await vessel!.scrollIntoView();
      const bounds = (await vessel!.boundingBox())!;
      const x = bounds.x + bounds.width / 2;
      const y = bounds.y + bounds.height / 2;
      await page.touchscreen.touchStart(x, y);
      await pause(450);
      await page.touchscreen.touchMove(x + 20, y);
      await page.touchscreen.touchEnd();
      await waitSettled(page);
      assert(await drops(page) > 0, 'pointer pour had no droplets');
      await click(page, 'Discard');
      await waitText(page, 'Live · vessel ready');
    };
    await pourByTouch();
    assert.deepEqual(await page.evaluate(() => window.orientationTrace.permissions), [], 'pouring prompted for tilt');

    if (mode === 'unsupported' || mode === 'direct') {
      assert.equal(await page.evaluate(() => window.orientationTrace.listeners), mode === 'direct' ? 1 : 0);
      assert.equal(await page.evaluate(() => [...document.querySelectorAll('button')].some((el) => el.textContent === 'Enable tilt steering')), false);
    } else {
      const enableTilt = await button(page, 'Enable tilt steering');
      await enableTilt.focus();
      await page.keyboard.press('Enter');
      await waitText(page, 'Waiting for tilt permission');
      assert.equal(await enableTilt.evaluate((el) => el.getAttribute('aria-disabled')), 'true');
      await page.keyboard.press('Enter');
      assert.deepEqual(await page.evaluate(() => window.orientationTrace.permissions), [true], 'tilt action must request once with activation');
      await page.evaluate(() => window.orientationTrace.finish?.());
      await waitText(page, mode === 'granted' ? 'Tilt steering enabled' : 'Tilt unavailable');
      await page.waitForFunction((expected) => window.orientationTrace.listeners === expected, {}, mode === 'granted' ? 1 : 0);
      if (mode !== 'granted') await pourByTouch();
    }
    assert.deepEqual(errors, [], 'orientation fallback threw a browser error');
    await page.close();
    console.log(`${mode}: tilt permission and pointer steering passed`);
  }
  for (const width of [1280, 390]) {
    const page = await browser.newPage();
    await page.setViewport({ width, height: 900 });
    if (width === 1280) await page.emulateMediaFeatures([{ name: 'prefers-reduced-motion', value: 'reduce' }]);
    const errors: string[] = [];
    let smokeBlocked = false;
    page.on('pageerror', (err) => {
      // React development builds also report caught errors to the browser.
      const message = String(err);
      if (width === 390 && message.endsWith('Failed to fetch dynamically imported module: http://localhost:5201/app/design/MoltenBackground.tsx')) return;
      errors.push(message);
    });
    await page.evaluateOnNewDocument(() => {
      sessionStorage.setItem('molten-pour:intro-seen', '1');
      const original = WebGLRenderingContext.prototype.drawArrays;
      (window as unknown as { vesselDraws: number }).vesselDraws = 0;
      WebGLRenderingContext.prototype.drawArrays = function(...args) {
        if ((this.canvas as HTMLCanvasElement).closest('[role="button"]')) (window as unknown as { vesselDraws: number }).vesselDraws++;
        return original.apply(this, args);
      };
    });
    let configBad = true;
    let listBad = true;
    let mintBad = true;
    let loseMintResponse = false;
    let mintExpired = false;
    const requests: MintRequest[] = [];
    const records: PourRecord[] = [];
    await page.setRequestInterception(true);
    page.on('request', (request) => {
      void (async () => {
        const path = new URL(request.url()).pathname;
        if (width === 390 && path.endsWith('/MoltenBackground.tsx')) {
          await request.abort();
          smokeBlocked = true;
          return;
        }
        const respond = (body: unknown, status = 200) => request.respond({ status, contentType: 'application/json', body: JSON.stringify(body) });
        if (path === '/api/config') {
          // Keep configuration pending long enough to try opening the vessel.
          await pause(300);
          await respond(configBad ? { maxTierIndex: -1 } : { maxTierIndex: 0 });
        } else if (path === '/api/pours' && request.method() === 'GET') {
          await respond(listBad ? { error: 'test listing failure' } : { records, summary: { count: records.length, totalCents: 0 } }, listBad ? 400 : 200);
        } else if (path === '/api/pours' && request.method() === 'POST') {
          const body = JSON.parse(request.postData()!) as MintRequest;
          requests.push(body);
          await pause(200);
          if (mintBad) { await respond({ error: 'temporarily unavailable' }, 503); return; }
          if (mintExpired) { await respond({ error: 'This pour has lapsed', code: 'expired' }, 400); return; }
          const replay = records.find((record) => record.timestampMs === body.timestampMs);
          const position = records.length + 1;
          const record: PourRecord = replay ?? {
            ...body, id: `journey-${position}`, ledgerPosition: position, amountCents: 0,
            violations: [], seed: 42, rarity: 'Common', rarityScore: 200,
            serial: `MP-${String(position).padStart(7, '0')}-002A`, batch: '001-Q', massGrams: body.telemetry.dropletsLanded * 3.79,
            issued: '2026-11-14',
          };
          if (!replay) records.unshift(record);
          if (loseMintResponse) { await request.abort('connectionreset'); return; }
          await respond(record, replay ? 200 : 201);
        } else await request.continue();
      })().catch((err) => errors.push(String(err)));
    });
    await page.goto('http://localhost:5201/', { waitUntil: 'domcontentloaded' });
    const vessel = await page.waitForSelector('[role="button"][aria-label="Hold to pour"]');
    await vessel!.focus();
    await page.keyboard.down('Space'); await pause(100); await page.keyboard.up('Space');
    assert.equal(await drops(page), 0, 'configuration loading must block pouring');
    await waitText(page, 'Available tiers could not be loaded');
    configBad = false;
    await click(page, 'Retry availability');
    await page.waitForFunction(() => document.querySelector('[aria-label="Hold to pour"]')?.getAttribute('aria-disabled') === 'false');

    await click(page, 'The collection');
    await waitText(page, 'Retry collection');
    assert.equal(await page.evaluate(() => (document.body.textContent ?? '').includes('The register is open and empty')), false);
    listBad = false;
    await click(page, 'Retry collection');
    await waitText(page, 'The register is open and empty');
    await click(page, 'The ceremony');

    // Dispatch both events in the same frame so the rig cannot acquire hold time.
    for (const input of ['pointer', 'keyboard']) {
      await vessel!.evaluate((el, input) => {
        if (input === 'pointer') {
          el.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, pointerId: 1 }));
          el.dispatchEvent(new PointerEvent('pointerup', { bubbles: true, pointerId: 1 }));
        } else {
          el.focus();
          el.dispatchEvent(new KeyboardEvent('keydown', { bubbles: true, key: ' ' }));
          el.dispatchEvent(new KeyboardEvent('keyup', { bubbles: true, key: ' ' }));
        }
      }, input);
      await waitText(page, 'Live · vessel ready');
      assert(await (await button(page, 'Complete disbursement')).evaluate((el) => el.disabled));
      assert.equal(requests.length, 0);
    }
    const beforeFullHold = await page.evaluate(() => Date.now());

    await vessel!.focus();
    await page.keyboard.down('Space'); await pause(600); await page.keyboard.up('Space');
    await waitSettled(page);
    const originalDrops = await drops(page);
    assert(originalDrops > 0, 'pour must land droplets');
    await click(page, 'The collection'); await pause(200); await click(page, 'The ceremony');
    await waitSettled(page);
    assert.equal(await drops(page), originalDrops, 'navigation lost telemetry');

    const before = await page.evaluate(() => (window as unknown as { vesselDraws: number }).vesselDraws);
    await page.waitForFunction(() => /0\/32/.test(document.body.textContent ?? ''), { timeout: 15000 });
    const resting = await page.evaluate(() => (window as unknown as { vesselDraws: number }).vesselDraws);
    await pause(300);
    assert.equal(await page.evaluate(() => (window as unknown as { vesselDraws: number }).vesselDraws), resting, 'idle vessel still draws');
    console.log(`${width}px: vessel draws before rest ${before}, at rest ${resting}, next 300ms 0`);
    await page.setViewport({ width, height: 850 });
    await page.waitForFunction((count) => (window as unknown as { vesselDraws: number }).vesselDraws > count, {}, resting);
    assert.equal(await drops(page), originalDrops, 'resize changed settled telemetry');

    const hasGL = await page.evaluate(() => {
      const canvas = document.querySelector('[role="button"] canvas') as HTMLCanvasElement;
      const gl = canvas.getContext('webgl');
      const ext = gl?.getExtension('WEBGL_lose_context');
      if (!ext) return false;
      (window as unknown as { restoreVessel: () => void }).restoreVessel = () => ext.restoreContext();
      ext.loseContext();
      return true;
    });
    assert(hasGL, 'WebGL test requires a working context');
    await waitText(page, 'The vessel could not be lit');
    await page.evaluate(() => (window as unknown as { restoreVessel: () => void }).restoreVessel());
    await page.waitForFunction(() => !(document.body.textContent ?? '').includes('The vessel could not be lit'));
    assert.equal(await drops(page), originalDrops, 'context restoration changed telemetry');

    await click(page, 'Complete disbursement');
    await page.waitForFunction(() => (document.querySelector('main') as HTMLElement).inert);
    assert(await (await button(page, 'The collection')).evaluate((el) => el.disabled), 'navigation enabled during seal');
    await waitText(page, 'The pour has been kept');
    assert.equal(requests.length, 3, 'expected bounded automatic retries');
    assert(requests[0].timestampMs >= beforeFullHold, 'short press retained its start time');
    mintBad = false;
    listBad = true;
    await click(page, 'Complete disbursement');
    await page.waitForSelector('.certificate-page');
    if (width === 390) assert(smokeBlocked, 'mobile journey must run with the smoke download blocked');
    assert(requests.every((r) => JSON.stringify(r) === JSON.stringify(requests[0])), 'retry changed request');
    assert.equal(requests[0].telemetry.dropletsLanded, originalDrops);
    assert(requests[0].telemetry.holdMs > 0);

    for (const mode of ['fit', 'full']) {
      if (mode === 'full') await click(page, 'View at 100');
      await page.evaluate(() => document.fonts.ready);
      await page.emulateMediaType('print');
      await page.evaluate(() => window.scrollTo(0, 0));
      const geometry = await page.$eval('.certificate-page', (el) => {
        const r = el.getBoundingClientRect();
        return { x: r.x, y: r.y, width: r.width, height: r.height, visible: getComputedStyle(el).visibility };
      });
      assert.equal(geometry.visible, 'visible');
      assert.equal(geometry.x, 0, 'printed sheet must start at left page edge');
      assert.equal(geometry.y, 0, 'printed sheet must start at top page edge');
      assert.equal(geometry.width, 794);
      assert.equal(geometry.height, 1123);
      const pdf = await page.pdf({ preferCSSPageSize: true, printBackground: true });
      assert.equal((Buffer.from(pdf).toString('latin1').match(/\/Type\s*\/Page[^s]/g) ?? []).length, 1, `${mode} printed multiple pages`);
      await page.emulateMediaType('screen');
    }
    await click(page, 'The collection');
    await waitText(page, 'Retry collection');
    assert.equal(await page.$$eval('.mp-tile', (tiles) => tiles.length), 1, 'failed refresh hid new mint');
    await page.click('.mp-tile');
    await page.waitForSelector('.certificate-page');
    await click(page, 'The ceremony');
    const freshVessel = await page.$('[aria-label="Hold to pour"]');
    assert.equal(await drops(page), 0, 'completed mint did not reset draft');
    await freshVessel!.focus();
    await page.keyboard.down('Space'); await pause(300);
    await page.evaluate(() => window.dispatchEvent(new Event('blur')));
    await page.keyboard.up('Space');
    await waitSettled(page);
    const stopped = await drops(page); await pause(300);
    assert.equal(await drops(page), stopped, 'blur did not close stream');

    await click(page, 'Discard');
    await freshVessel!.focus();
    await page.keyboard.down('Space'); await pause(300);
    await page.evaluate(() => {
      Object.defineProperty(document, 'hidden', { configurable: true, value: true });
      document.dispatchEvent(new Event('visibilitychange'));
    });
    await page.keyboard.up('Space'); await pause(100);
    const hiddenDraws = await page.evaluate(() => (window as unknown as { vesselDraws: number }).vesselDraws);
    await pause(200);
    assert.equal(await page.evaluate(() => (window as unknown as { vesselDraws: number }).vesselDraws), hiddenDraws);
    await page.evaluate(() => {
      delete (document as unknown as { hidden?: boolean }).hidden;
      document.dispatchEvent(new Event('visibilitychange'));
    });
    await waitSettled(page);

    // Leaving while still pouring must close and preserve the draft.
    await click(page, 'Discard');
    await freshVessel!.focus();
    await page.keyboard.down('Space'); await pause(400);
    await page.evaluate(() => [...document.querySelectorAll('nav button')].find((b) => b.textContent?.includes('The collection'))?.dispatchEvent(new MouseEvent('click', { bubbles: true })));
    await page.keyboard.up('Space'); await pause(200);
    await click(page, 'The ceremony');
    await waitSettled(page);
    assert((await drops(page)) > 0, 'navigation during pouring lost draft');

    if (width === 1280) {
      const savedDrops = await drops(page);
      const beforeReplay = requests.length;
      await page.reload();
      await waitText(page, 'Seal saved pour');
      assert.equal(await page.$('[aria-label="Hold to pour"]'), null, 'saved pour must block a new draft');
      loseMintResponse = true;
      await click(page, 'Seal saved pour');
      await waitText(page, 'The pour has been kept');
      assert.equal(records.length, 2, 'dropped responses must still represent one committed record');
      assert.equal(requests[beforeReplay].telemetry.dropletsLanded, savedDrops);

      await page.reload();
      loseMintResponse = false;
      await click(page, 'Seal saved pour');
      await page.waitForSelector('.certificate-page');
      await waitText(page, records[0].serial);
      assert.deepEqual(requests.slice(beforeReplay), Array(4).fill(requests[beforeReplay]), 'reload changed the seal request');
      assert.equal(records.length, 2, 'retry appended a duplicate');

      await page.reload();
      const vesselSelector = '[aria-label="Hold to pour"]';
      const settleNewPour = async () => {
        await page.waitForFunction(() => document.querySelector('[aria-label="Hold to pour"]')?.getAttribute('aria-disabled') === 'false');
        await page.focus(vesselSelector);
        await page.keyboard.down('Space'); await pause(300); await page.keyboard.up('Space');
        await waitSettled(page);
      };
      await settleNewPour();
      await page.reload();
      await waitText(page, 'Seal saved pour');
      mintExpired = true;
      await click(page, 'Seal saved pour');
      await waitText(page, 'This pour has lapsed');
      await page.reload();
      await settleNewPour();
      await page.reload();
      await waitText(page, 'Seal saved pour');
      await click(page, 'Discard');
      await page.reload();
      await page.waitForSelector(vesselSelector);
      assert.equal(await page.$('#saved-pour-heading'), null, 'discarded draft returned after reload');
      console.log('Saved pour survives reload and lost mint response, then clears on seal, expiry, or discard');
    }
    assert.deepEqual(errors, [], 'browser errors');
    await page.close();
    console.log(`${width}px: configuration, collection, navigation, retry, context loss, print, and focus journeys passed`);
  }
  // Exercise a large collection without sending its full contents to Chrome.
  {
    const page = await browser.newPage();
    await page.emulateMediaFeatures([{ name: 'prefers-reduced-motion', value: 'reduce' }]);
    await page.evaluateOnNewDocument(() => sessionStorage.setItem('molten-pour:intro-seen', '1'));
    const specimen: PourRecord = {
      id: 'p-1001', ledgerPosition: 1001, tierIndex: 1, amountCents: 299,
      timestampMs: 1_700_000_000_000, telemetry: { dropletsLanded: 1, peakVelocity: 5, tiltEnergy: 0, holdMs: 400 },
      violations: [], seed: 42, rarity: 'Common', rarityScore: 0, serial: 'MP-0001001-002A', batch: '001-Q', massGrams: 3.79, issued: '2026-11-14',
    };
    const rows = Array.from({ length: 1000 }, (_, index) => ({ ...specimen, id: `p-${1000 - index}`, ledgerPosition: 1000 - index }));
    const pages: Array<{ before: number; limit: number; size: number }> = [];
    let failMore = true;
    await page.setRequestInterception(true);
    page.on('request', async (request) => {
      const { pathname, searchParams } = new URL(request.url());
      const respond = (body: unknown, status = 200) => request.respond({ status, contentType: 'application/json', body: JSON.stringify(body) });
      if (pathname === '/api/config') await respond({ maxTierIndex: 0 });
      else if (pathname === '/api/pours' && request.method() === 'POST') {
        const minted = { ...specimen, ...JSON.parse(request.postData()!), amountCents: 0 };
        rows.unshift(minted);
        await respond(minted, 201);
      } else if (pathname === '/api/pours') {
        const before = Number(searchParams.get('before'));
        const limit = Number(searchParams.get('limit'));
        if (before && failMore) { await respond({ error: 'test page failure' }, 400); return; }
        const remaining = rows.filter((record) => !before || record.ledgerPosition < before);
        const records = remaining.slice(0, limit);
        pages.push({ before, limit, size: records.length });
        await respond({
          records,
          nextBefore: remaining.length > limit ? records.at(-1)?.ledgerPosition : undefined,
          summary: before ? undefined : { count: rows.length, totalCents: 299_000 },
        });
      } else await request.continue();
    });
    await page.goto('http://localhost:5201/', { waitUntil: 'networkidle0' });
    assert(pages.length > 0 && pages.every(({ before, limit, size }) => !before && limit === 60 && size === 60));
    await click(page, 'The collection');
    await waitText(page, 'USD 2990.00 rendered irrecoverable');
    const tileCount = () => page.$$eval('.mp-tile', (tiles) => tiles.length);
    assert.equal(await tileCount(), 60);
    await click(page, 'Show more');
    await waitText(page, 'Retry collection');
    assert.equal(await tileCount(), 60, 'failed next page hid the first page');
    failMore = false;
    await click(page, 'Retry collection');
    await page.waitForFunction(() => document.querySelectorAll('.mp-tile').length === 120);
    assert.deepEqual(pages.filter(({ before }) => before), [{ before: 941, limit: 60, size: 60 }]);
    assert.deepEqual(
      await page.$$eval('.mp-tile', (tiles) => tiles.map((tile) => Number(tile.textContent?.match(/№([\d,]+)/)?.[1].replaceAll(',', '')))),
      Array.from({ length: 120 }, (_, index) => 1000 - index),
    );

    await click(page, 'The ceremony');
    await page.focus('[aria-label="Hold to pour"]');
    await page.keyboard.down('Space'); await pause(400); await page.keyboard.up('Space');
    await waitSettled(page);
    const beforeMint = pages.length;
    await click(page, 'Complete disbursement');
    await page.waitForSelector('.certificate-page');
    await waitText(page, 'The collection · 1001');
    assert.deepEqual(pages.slice(beforeMint), [{ before: 0, limit: 60, size: 60 }]);
    await click(page, 'The collection');
    await page.waitForSelector('.mp-tile');
    assert.equal(await tileCount(), 60);
    assert.match(await page.$eval('.mp-tile', (tile) => tile.textContent ?? ''), /№1,001/);
    await page.close();
    console.log('1,000-record collection: bounded startup and mint refresh, cursor retry, ordering, and totals passed');
  }
} finally {
  await browser?.close();
  await server.close();
}
