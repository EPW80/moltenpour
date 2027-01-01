/**
 * App.tsx — the index
 *
 * A schedule of disbursements. The page is a ledger sheet: a hairline column
 * grid, a vertical folio rail down the left edge, a ruled head, and three views
 * beneath it — the ceremony, the collection, the certificate.
 *
 * The shell owns everything that changes between views and everything two views
 * both need. Phase and rarity live here rather than in the ceremony because the
 * header's status lamp and the footer's hint read them, but nothing that moves
 * at sixty hertz reaches this file: the rig keeps that in refs, and the readout
 * is painted straight into the DOM. See app/ceremony/PourScreen.tsx.
 *
 * IMPORTANT: there is no "Pour again" call to action on the certificate view, no
 * celebratory copy anywhere, and nothing that frames a pour as a randomized
 * outcome. Those are hard constraints from the product brief, not preferences.
 */

import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';

import { TIERS } from './ceremony/tiers';
import { PourScreen, type Phase } from './ceremony/PourScreen';
import { APP_GROUND, COLOR, COLUMN_RULE, FONT, RARITY_PRESENTATION, RADIUS } from './design/tokens';
import { useIsWide } from './design/viewport';
import { hasWebGL2 } from './design/webgl';
import { readSettledDraft, writeSettledDraft } from './pour/settledDraft';
import { Intro, introInitial } from './intro/Intro';
import { ErrorBoundary } from './ErrorBoundary';
import type { Rarity } from './sigil/rarity';
import { ApiError, createCheckout, getCheckoutBalance, getCheckoutOrder, getConfig, listPourPage, mintPour } from './pour/api';
import type { CheckoutBalance, CollectionSummary, MintRequest, PourRecord } from './pour/record';

import { checkoutKey, clearCheckoutKey, clearCheckoutReturn, readCheckoutReturn } from './pour/checkout';

import './certificate/fonts/bodoni.css';
import './certificate/print.css';

type View = 'ceremony' | 'collection' | 'certificate';

// Views load on first use. The decorative WebGL ground mounts after the intro.
const Gallery = lazy(() => import('./collection/Gallery').then((m) => ({ default: m.Gallery })));
const CertificateView = lazy(() => import('./certificate/CertificateView').then((m) => ({ default: m.CertificateView })));
const MoltenBackground = lazy(() => import('./design/MoltenBackground').then((m) => ({ default: m.MoltenBackground })));

/**
 * How long the seal is held before the certificate appears.
 *
 * The pause is the ceremony's last act, not a loading spinner — the record is
 * already minted by the time it ends. Reduced motion takes the short path.
 */
const SEAL_MS = 1400;
const SEAL_REDUCED_MS = 260;

const STATUS_LINE: Record<Phase, string> = {
  idle: 'Live · vessel ready',
  pouring: 'Live · stream open',
  settling: 'Live · settling',
  settled: 'Live · stream closed',
};

function prefersReducedMotion(): boolean {
  return typeof window !== 'undefined' && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}


/**
 * What the notice band says about a failed call, chosen by ApiError.code. A raw
 * error string never reaches the UI: the server's own sentence is shown only
 * for a refusal, where it is the explanation.
 */
function mintNotice(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.retryable)
      return 'The ledger could not be reached. The pour has been kept; seal it again.';
    if (e.code === 'expired')
      return 'This pour has lapsed and can no longer be sealed. Begin again.';
    if (e.code === 'payment_required' || e.code === 'sample_used')
      return e.message;
    if (e.code === 'conflict')
      return `The ledger already holds a different record for this pour. ${e.message}`;
    return `The record could not be sealed. ${e.message}`;
  }
  return 'The record could not be sealed.';
}

function readNotice(e: unknown): string {
  return e instanceof ApiError && !e.retryable
    ? `The ledger refused the listing. ${e.message}`
    : 'The ledger could not be reached. The collection may be out of date.';
}

export function App() {
  const [view, setView] = useState<View>('ceremony');
  const [pours, setPours] = useState<PourRecord[]>([]);
  const [current, setCurrent] = useState<PourRecord | null>(null);
  const [recoveredDraft, setRecoveredDraft] = useState(readSettledDraft);
  const [notice, setNotice] = useState<string | null>(null);
  const [sealing, setSealing] = useState(false);
  // Rendering resumes at fade start; interaction waits until the overlay is gone.
  const [introBusy, setIntroBusy] = useState(() => introInitial() !== 'done');
  const [introVisible, setIntroVisible] = useState(introBusy);
  const [showDecorativeGround, setShowDecorativeGround] = useState(false);
  const wasIntroVisible = useRef(introVisible);
  const navRef = useRef<HTMLElement>(null);

  useLayoutEffect(() => {
    if (wasIntroVisible.current && !introVisible) {
      navRef.current?.querySelector<HTMLButtonElement>('[aria-current="page"]')?.focus({ preventScroll: true });
    }
    wasIntroVisible.current = introVisible;
  }, [introVisible]);

  useEffect(() => {
    if (introVisible) return;
    const motion = window.matchMedia('(prefers-reduced-motion: reduce)');
    const updateGround = () => setShowDecorativeGround(!motion.matches && hasWebGL2());
    motion.addEventListener('change', updateGround);
    updateGround();
    return () => motion.removeEventListener('change', updateGround);
  }, [introVisible]);

  const [tierIndex, setTierIndex] = useState(0);
  const [maxTierIndex, setMaxTierIndex] = useState(0);
  const [checkoutCeiling, setCheckoutCeiling] = useState<number>();
  const [checkoutTaxExclusive, setCheckoutTaxExclusive] = useState(false);
  const [balance, setBalance] = useState<CheckoutBalance>();
  const [checkoutBusy, setCheckoutBusy] = useState(false);
  const checkoutPending = useRef(false);
  const [checkoutReturn, setCheckoutReturn] = useState(readCheckoutReturn);
  const checkoutActive = checkoutCeiling !== undefined;
  const [configState, setConfigState] = useState<'loading' | 'ready' | 'error'>('loading');
  // Keep the decision when PourScreen remounts after a pour is cleared.
  const [tiltPermission, setTiltPermission] = useState<'idle' | 'pending' | 'granted' | 'unavailable'>('idle');
  const orientation = typeof window === 'undefined' ? undefined : window.DeviceOrientationEvent as
    (typeof DeviceOrientationEvent & { requestPermission?: () => Promise<string> }) | undefined;
  const requiresTiltPermission = typeof orientation?.requestPermission === 'function';
  const tiltEnabled = !!orientation && (!requiresTiltPermission || tiltPermission === 'granted');
  const [collectionState, setCollectionState] = useState<'loading' | 'ready' | 'error'>('loading');
  const [collectionNotice, setCollectionNotice] = useState<string | null>(null);
  const [collectionSummary, setCollectionSummary] = useState<CollectionSummary>();
  const [nextBefore, setNextBefore] = useState<number>();
  const [failedBefore, setFailedBefore] = useState<number>();
  const [draftGeneration, setDraftGeneration] = useState(0);
  const [phase, setPhase] = useState<Phase>(recoveredDraft ? 'settled' : 'idle');
  const [rarity, setRarity] = useState<Rarity>('Common');
  const phaseRef = useRef(phase);
  phaseRef.current = phase;

  const wide = useIsWide();
  const sealTimer = useRef<number | null>(null);
  const mintPending = useRef(false);
  const listingSequence = useRef(0);
  const configSequence = useRef(0);
  const refresh = useCallback(async (before?: number) => {
    const sequence = ++listingSequence.current;
    setCollectionState('loading');
    setCollectionNotice(null);
    try {
      const page = await listPourPage(before);
      if (sequence !== listingSequence.current) return;
      setPours((records) => before === undefined ? page.records : [...records, ...page.records]);
      if (page.summary) setCollectionSummary(page.summary);
      setNextBefore(page.nextBefore);
      setCollectionState('ready');
    } catch (e) {
      if (sequence !== listingSequence.current) return;
      setFailedBefore(before);
      setCollectionState('error');
      setCollectionNotice(readNotice(e));
    }
  }, []);

  const loadConfig = useCallback(async () => {
    const sequence = ++configSequence.current;
    setConfigState('loading');
    try {
      const { maxTierIndex: max, checkoutMaxTierIndex: ceiling, checkoutTaxExclusive: taxExclusive } = await getConfig();
      const currentBalance = ceiling === undefined ? undefined : await getCheckoutBalance();
      if (sequence !== configSequence.current) return;
      setMaxTierIndex(max);
      setCheckoutCeiling(ceiling);
      setCheckoutTaxExclusive(taxExclusive === true);
      setBalance(currentBalance);
      setTierIndex((selected) => selected <= (ceiling ?? max) ||
        currentBalance?.credits.some((order) => order.tierIndex === selected) ? selected : 0);
      setConfigState('ready');
    } catch {
      if (sequence === configSequence.current) setConfigState('error');
    }
  }, []);

  useEffect(() => {
    let active = true;
    void loadConfig().then(() => { if (active) void refresh(); });
    return () => { active = false; };
  }, [refresh, loadConfig]);

  const refreshBalance = useCallback(async () => {
    try { setBalance(await getCheckoutBalance()); }
    catch { setNotice('The order balance could not be checked. Reload to refresh it.'); }
  }, []);

  useEffect(() => {
    if (!checkoutActive || !checkoutReturn) return;
    clearCheckoutReturn();
    const { id, cancelled } = checkoutReturn;
    let stopped = false;
    let timer: number | undefined;
    const poll = async (attempt: number) => {
      try {
        const order = await getCheckoutOrder(id);
        if (stopped) return;
        if (order.status === 'paid') {
          clearCheckoutKey(order.tierIndex);
          if (phaseRef.current === 'idle') setTierIndex(order.tierIndex);
          setNotice('Payment confirmed. Hold the vessel to use your paid order.');
          setCheckoutReturn(null);
          void refreshBalance();
        } else if (order.status === 'pending' && !cancelled && attempt < 20) {
          if (phaseRef.current === 'idle') setTierIndex(order.tierIndex);
          setNotice('Waiting for Stripe to confirm payment…');
          timer = window.setTimeout(() => void poll(attempt + 1), 1500);
        } else {
          if (order.status !== 'pending') clearCheckoutKey(order.tierIndex);
          setNotice(cancelled ? 'Checkout was cancelled. You can resume it from the tier schedule.' :
            order.status === 'pending' ? 'Payment is still pending. Reload to check for your order.' :
              `This order is ${order.status}.`);
          setCheckoutReturn(null);
        }
      } catch {
        if (!stopped) {
          setNotice('This browser could not read the order. Reload to check your order balance.');
          setCheckoutReturn(null);
        }
      }
    };
    void poll(0);
    return () => { stopped = true; window.clearTimeout(timer); };
  }, [checkoutActive, checkoutReturn, refreshBalance]);

  const openCheckout = useCallback(async (tier: number) => {
    if (checkoutPending.current || checkoutReturn || checkoutCeiling === undefined || tier > checkoutCeiling) return;
    checkoutPending.current = true;
    setCheckoutBusy(true);
    setNotice(null);
    try {
      const { order, checkoutUrl } = await createCheckout(tier, checkoutKey(tier));
      if (checkoutUrl) {
        window.location.assign(checkoutUrl);
      } else if (order.status === 'paid') {
        clearCheckoutKey(tier);
        await refreshBalance();
        setNotice('Payment confirmed. Hold the vessel to use your paid order.');
      } else {
        if (order.status !== 'pending') clearCheckoutKey(tier);
        setNotice(order.status === 'pending' ? 'Payment is pending. Reload to check your order.' :
          `The previous order is ${order.status}. Select Checkout to start a new order.`);
      }
    } catch (e) {
      if (e instanceof ApiError && e.code === 'checkout_retry_expired') clearCheckoutKey(tier);
      setNotice(e instanceof ApiError ? e.message : 'Checkout could not be opened. Try again.');
    } finally {
      checkoutPending.current = false;
      setCheckoutBusy(false);
    }
  }, [checkoutCeiling, checkoutReturn, refreshBalance]);

  useEffect(() => () => {
    if (sealTimer.current !== null) window.clearTimeout(sealTimer.current);
    listingSequence.current++;
    configSequence.current++;
  }, []);

  const clearDraft = useCallback(() => {
    writeSettledDraft(null);
    setRecoveredDraft(null);
    setDraftGeneration((generation) => generation + 1);
    setPhase('idle');
    setRarity('Common');
  }, []);

  const mint = useCallback((request: MintRequest) => {
    if (mintPending.current) return;
    mintPending.current = true;
    setSealing(true);
    setNotice(null);
    const held = new Promise<void>((resolve) => {
      sealTimer.current = window.setTimeout(resolve, prefersReducedMotion() ? SEAL_REDUCED_MS : SEAL_MS);
    });
    void (async () => {
      try {
        const [record] = await Promise.all([mintPour(request), held]);
        setPours((records) => [record, ...records.filter((p) => p.id !== record.id)]
          .sort((a, b) => b.ledgerPosition - a.ledgerPosition));
        setCurrent(record);
        setView('certificate');
        clearDraft();
        void refresh();
        if (checkoutActive) void refreshBalance();
      } catch (e) {
        await held;
        setNotice(mintNotice(e));
        // A lapsed pour cannot be resealed: the server's settle window has
        // closed over its start time. Clear the retained draft so the schedule
        // returns to idle instead of offering a seal that can never succeed.
        if (e instanceof ApiError && ['expired', 'payment_required', 'sample_used'].includes(e.code)) {
          clearDraft();
          if (checkoutActive) void refreshBalance();
        }
      } finally {
        mintPending.current = false;
        setSealing(false);
      }
    })();
  }, [checkoutActive, clearDraft, refresh, refreshBalance]);

  const { accent } = RARITY_PRESENTATION[rarity];
  const poured = phase !== 'idle';
  const credit = balance?.credits.find((order) => order.tierIndex === tierIndex);
  const canPour = !checkoutActive || (tierIndex === 0 ? balance?.sampleAvailable === true : credit !== undefined);
  const canBuy = checkoutActive && !credit && tierIndex > 0 && tierIndex <= checkoutCeiling;
  const tierOptions = TIERS.filter((tier) => tier.index <= (checkoutCeiling ?? maxTierIndex) ||
    balance?.credits.some((order) => order.tierIndex === tier.index)).map((tier) => tier.index);
  const checkoutNotice = checkoutActive && !poured && tierIndex === 0 && balance?.sampleAvailable === false
    ? 'This browser has already sealed its Sample.' : null;

  const canEnableTilt = tiltPermission === 'idle' && view === 'ceremony' && !introVisible &&
    !sealing && configState === 'ready' && !poured;
  const enableTilt = async () => {
    if (!canEnableTilt || !orientation?.requestPermission) return;
    setTiltPermission('pending');
    try {
      const permission = await orientation.requestPermission();
      setTiltPermission(permission === 'granted' ? 'granted' : 'unavailable');
    } catch {
      setTiltPermission('unavailable');
    }
  };

  const footerHint =
    view !== 'ceremony'
      ? 'All disbursements are irreversible'
      : poured
        ? 'Release to settle · discard to begin again'
        : '↑ ↓ traverse tiers · hold the vessel to pour';

  return (
    <div
      data-hide-guide={introVisible || sealing || view !== 'ceremony' || undefined}
      style={{
        position: 'relative',
        minHeight: '100vh',
        boxSizing: 'border-box',
        background: APP_GROUND,
        color: COLOR.goldBody,
        fontFamily: FONT.instrument,
      }}
    >
      {!introVisible && showDecorativeGround && view !== 'certificate' && (
        <ErrorBoundary fallback={null}>
          <Suspense fallback={null}>
            <MoltenBackground dimmed={phase === 'pouring'} />
          </Suspense>
        </ErrorBoundary>
      )}
      {/* The ledger-paper ground, full-bleed. Decorative, and never in the way
          of a pointer. */}
      <div style={{ position: 'absolute', inset: 0, pointerEvents: 'none', opacity: 0.5, backgroundImage: COLUMN_RULE }} />

      {/* The centred sheet. The ground above is full-bleed; everything ruled
          lives inside this container so an ultra-wide screen cannot push the
          vessel and the ledger to opposite edges. */}
      <div
        ref={(el) => { if (el) el.inert = introVisible; }}
        style={{
          maxWidth: 1360,
          margin: '0 auto',
          width: '100%',
          boxSizing: 'border-box',
          padding: 'clamp(18px, 3vw, 30px) clamp(16px, 3vw, 34px) 0',
          display: 'grid',
          gap: '0 clamp(16px, 2.4vw, 30px)',
          // The 36px track is the folio rail, which spans every row.
          gridTemplateColumns: wide ? '36px minmax(0, 1fr)' : 'minmax(0, 1fr)',
          // IMPORTANT: rows are content-sized, and must stay that way. The default
          // align-content stretches auto rows to fill a grid taller than its
          // content, which this one is whenever a view is short — the collection
          // with a couple of tiles. That pulled the header down the page and left
          // the active tab's rule floating an inch under its own label.
          alignContent: 'start',
        }}
      >

      {wide && (
        <aside
          className="app-chrome"
          aria-hidden="true"
          style={{
            position: 'relative',
            gridRow: '1 / span 4',
            display: 'flex',
            flexDirection: 'column',
            alignItems: 'center',
            justifyContent: 'space-between',
            paddingBottom: 26,
            borderRight: `1px solid ${COLOR.ruleRail}`,
          }}
        >
          <span style={{ writingMode: 'vertical-rl', fontSize: 11, letterSpacing: '4.5px', textTransform: 'uppercase', color: COLOR.goldLabel, whiteSpace: 'nowrap' }}>
            Office of Disbursement · Folio {pours.length > 0 ? pours[0].ledgerPosition.toLocaleString('en-US') : '—'}
          </span>
          <span style={{ writingMode: 'vertical-rl', fontFamily: FONT.display, fontStyle: 'italic', fontSize: 14, letterSpacing: '1px', color: COLOR.goldFaint, whiteSpace: 'nowrap' }}>
            non revertitur
          </span>
        </aside>
      )}

      <header
        className="app-chrome"
        style={{
          position: 'relative',
          display: 'flex',
          flexWrap: 'wrap',
          alignItems: 'flex-end',
          justifyContent: 'space-between',
          gap: '16px 24px',
          borderBottom: `1px solid ${COLOR.ruleMid}`,
          paddingBottom: 18,
        }}
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10, minWidth: 0 }}>
          <span style={{ fontSize: 11, letterSpacing: '3.6px', textTransform: 'uppercase', color: COLOR.goldLabel }}>
            A schedule of disbursements, rendered in liquid
          </span>
          <h1
            style={{
              margin: 0,
              fontFamily: FONT.display,
              fontWeight: 400,
              fontSize: 'clamp(38px, 5.2vw, 62px)',
              lineHeight: 0.92,
              letterSpacing: '-1px',
              color: COLOR.goldCream,
              textShadow: `0 0 44px ${COLOR.ruleActive}`,
            }}
          >
            MoltenPour Index
          </h1>
          {view === 'ceremony' && (
            <p style={{ margin: 0, maxWidth: '64ch', fontSize: 14, lineHeight: 1.5 }}>
              Pour simulated molten metal to create a sigil and a printable Certificate of Waste.{' '}
              <a className="guide-link" href="#guide">How it works</a>
            </p>
          )}
        </div>

        <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: 10, fontSize: 11, letterSpacing: '2.6px', textTransform: 'uppercase', color: COLOR.goldLabel, whiteSpace: 'nowrap' }}>
          <span style={{ display: 'flex', alignItems: 'center', gap: 9, padding: '6px 12px 6px 8px', border: `1px solid ${COLOR.ruleStage}`, borderRadius: RADIUS.pill, background: 'rgba(22,11,26,.6)' }}>
            {/* The live status indicator. */}
            <span style={{ position: 'relative', display: 'flex', alignItems: 'center', justifyContent: 'center', width: 14, height: 14, border: `1px solid ${COLOR.ruleActive}`, borderRadius: '50%' }}>
              <span className="mp-breathe" style={{ width: 4, height: 4, borderRadius: '50%', background: accent }} />
            </span>
            <span>{view !== 'ceremony' ? 'Live · register open' :
              configState === 'loading' ? 'Checking tiers…' : STATUS_LINE[phase]}</span>
          </span>
          <span style={{ fontFamily: FONT.display, fontStyle: 'italic', fontSize: 15, letterSpacing: '.5px', textTransform: 'none', color: COLOR.goldFaint }}>
            rev. vii — mmxxvi
          </span>
        </div>
      </header>

      <nav ref={navRef} className="app-chrome" style={{ position: 'relative', display: 'flex', flexWrap: 'wrap', gap: 6, padding: '16px 0 0' }}>
        <Tab disabled={sealing} active={view === 'ceremony'} onClick={() => setView('ceremony')}>
          The ceremony
        </Tab>
        <Tab disabled={sealing} active={view === 'collection'} onClick={() => setView('collection')}>
          The collection · {collectionSummary?.count ?? '—'}
        </Tab>
        {current && (
          <Tab disabled={sealing} active={view === 'certificate'} onClick={() => setView('certificate')}>
            The certificate
          </Tab>
        )}
      </nav>

      <main id="ceremony" tabIndex={-1} ref={(el) => { if (el) el.inert = sealing; }} style={{ position: 'relative', paddingTop: 'clamp(20px, 2.6vw, 32px)' }}>
        <div hidden={view !== 'ceremony'}>
          {recoveredDraft ? (
            <section aria-labelledby="saved-pour-heading" style={{ border: `1px solid ${COLOR.ruleMid}`, borderRadius: RADIUS.panel, padding: 24 }}>
              <h2 id="saved-pour-heading">Saved pour</h2>
              {notice && <p role="alert">{notice}</p>}
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 12 }}>
                <button type="button" disabled={sealing} onClick={() => mint(recoveredDraft)}>Seal saved pour</button>
                <button type="button" disabled={sealing} onClick={() => { clearDraft(); setNotice(null); }}>Discard</button>
              </div>
            </section>
          ) : (
            <>
              {configState === 'error' && <p role="alert">Available tiers could not be loaded. <button type="button" onClick={() => void loadConfig()}>Retry availability</button></p>}
              {requiresTiltPermission && (introVisible || configState === 'loading') && (
                <div aria-hidden="true" style={{ height: 56 }} />
              )}
              {requiresTiltPermission && !introVisible && configState === 'ready' && (
                <div style={{ display: 'flex', flexWrap: 'wrap', gap: '4px 12px', alignItems: 'center', marginBottom: 12 }}>
                  <button
                    type="button"
                    aria-disabled={!canEnableTilt}
                    onClick={() => void enableTilt()}
                    style={{
                      minHeight: 44,
                      padding: '0 14px',
                      font: 'inherit',
                      color: canEnableTilt ? COLOR.goldCream : COLOR.goldFaint,
                      background: 'transparent',
                      border: `1px solid ${COLOR.ruleMid}`,
                      borderRadius: RADIUS.button,
                      cursor: canEnableTilt ? 'pointer' : 'default',
                    }}
                  >
                    Enable tilt steering
                  </button>
                  <span role="status">
                    {tiltPermission === 'pending' && 'Waiting for tilt permission…'}
                    {tiltPermission === 'granted' && 'Tilt steering enabled.'}
                    {tiltPermission === 'unavailable' && 'Tilt unavailable. Use pointer steering.'}
                  </span>
                </div>
              )}
              <PourScreen
                key={draftGeneration}
                active={view === 'ceremony' && !introBusy}
                enabled={configState === 'ready' && !introVisible}
                tiltEnabled={tiltEnabled}
                tierIndex={tierIndex}
                onTierIndex={setTierIndex}
                tierOptions={tierOptions}
                canPour={canPour}
                orderId={credit?.id}
                paidAmountCents={credit?.amountCents}
                onCheckout={canBuy ? () => void openCheckout(tierIndex) : undefined}
                checkoutBusy={checkoutBusy || checkoutReturn !== null}
                taxExclusive={checkoutTaxExclusive}
                phase={phase}
                onPhase={setPhase}
                rarity={rarity}
                onRarity={setRarity}
                notice={notice ?? checkoutNotice}
                onNotice={setNotice}
                sealing={sealing}
                wide={wide}
                onMint={mint}
              />
            </>
          )}
        </div>

        {view === 'collection' && (
          <Suspense fallback={<p role="status">Reading the collection…</p>}>
            <Gallery
              state={collectionState}
              notice={collectionNotice}
              onRetry={() => void refresh(failedBefore)}
              onLoadMore={nextBefore === undefined ? undefined : () => void refresh(nextBefore)}
              totalCents={collectionSummary?.totalCents}
              pours={pours}
              current={current}
              wide={wide}
              onSelect={(pour) => {
                setCurrent(pour);
                setView('certificate');
              }}
            />
          </Suspense>
        )}

        {view === 'certificate' && current && (
          <Suspense fallback={null}>
            <CertificateView pour={current} />
          </Suspense>
        )}
      </main>

      <footer
        className="app-chrome"
        ref={(el) => { if (el) el.inert = sealing; }}
        style={{
          position: 'relative',
          display: 'flex',
          flexWrap: 'wrap',
          justifyContent: 'space-between',
          alignItems: 'center',
          gap: '10px 20px',
          marginTop: 30,
          padding: '14px 0 18px',
          borderTop: `1px solid ${COLOR.ruleFooter}`,
          fontSize: 11,
          letterSpacing: '2.4px',
          textTransform: 'uppercase',
          color: COLOR.goldFaint,
        }}
      >
        <span>All pours final · gratitude non-transferable</span>
        <span>{footerHint}</span>
        <span>
          Advertisement ·{' '}
          <a
            href="https://sugar-daddy.dev40.workers.dev/"
            target="_blank"
            rel="sponsored noreferrer"
            aria-label="Sugar Daddy (opens in a new tab)"
            style={{ textDecoration: 'underline' }}
          >
            Sugar Daddy
          </a>
        </span>
      </footer>
      </div>

      {/* The opening sequence overlays everything until it fades into the ceremony. */}
      <Intro onBusyChange={setIntroBusy} onDismiss={() => setIntroVisible(false)} />

      {sealing && (
        <div
          className="app-chrome"
          role="status"
          style={{
            position: 'fixed',
            inset: 0,
            zIndex: 20,
            background: COLOR.shadeDeep,
            display: 'flex',
            flexDirection: 'column',
            alignItems: 'center',
            justifyContent: 'center',
            gap: 20,
          }}
        >
          <span className="mp-rise" style={{ fontSize: 11, letterSpacing: '4.5px', textTransform: 'uppercase', color: COLOR.goldLabel }}>
            Sealing the record
          </span>
          <span style={{ position: 'relative', display: 'block', width: 230, height: 1, background: COLOR.ruleRow, overflow: 'hidden' }}>
            <span className="mp-seal" style={{ position: 'absolute', left: 0, top: 0, height: 1, background: COLOR.goldHot }} />
          </span>
          <span className="mp-rise" style={{ fontFamily: FONT.display, fontStyle: 'italic', fontSize: 26, letterSpacing: '1.5px', color: COLOR.goldCream }}>
            non revertitur
          </span>
        </div>
      )}
    </div>
  );
}

function Tab({ active, disabled, onClick, children }: { active: boolean; disabled: boolean; onClick: () => void; children: React.ReactNode }) {
  return (
    <button
      type="button"
      onClick={onClick}
      disabled={disabled}
      aria-current={active ? 'page' : undefined}
      style={{
        padding: '9px 16px',
        borderRadius: RADIUS.tab,
        border: `1px solid ${active ? 'rgba(245,214,122,.4)' : 'rgba(201,146,46,.14)'}`,
        background: active ? 'rgba(201,146,46,.12)' : 'transparent',
        color: active ? COLOR.goldCream : COLOR.goldLabel,
        fontFamily: FONT.instrument,
        fontSize: 11,
        letterSpacing: '3px',
        textTransform: 'uppercase',
        cursor: 'pointer',
        transition: 'background .2s, color .2s, border-color .2s',
      }}
    >
      {children}
    </button>
  );
}
