/**
 * api.ts — the one typed client for the ledger API
 *
 * Everything that talks to the server goes through apiFetch: the app, and the
 * certificate script in Node. It owns the base URL, the timeout, the bounded
 * retry, and the shape of a failure, so no caller sees a bare fetch error, a
 * statusText, or a raw response body.
 *
 * Retrying is safe for every call here, including the mint: the server mints
 * idempotently on (owner, timestampMs), so a replay returns the same record.
 */

import { TIERS } from "../ceremony/tiers";
import { RARITIES } from "../sigil/rarity";
import type { CheckoutBalance, CheckoutOrder, MintRequest, PourPage, PourRecord, ServerConfig } from "./record";

/**
 * network   the request never got an answer (offline, refused, reset)
 * timeout   no answer inside the budget
 * client    the server refused the request; sending it again will not help
 * server    the server failed; it may succeed on another attempt
 * conflict  the request contradicts what the ledger already holds (409)
 */
export type ApiErrorCode = "network" | "timeout" | "client" | "server" | "conflict" | "expired" | "payment_required" | "sample_used" | "checkout_retry_expired";

export class ApiError extends Error {
  readonly status: number;
  readonly code: ApiErrorCode;
  readonly retryable: boolean;

  constructor(code: ApiErrorCode, status: number, message: string) {
    super(message);
    this.name = "ApiError";
    this.code = code;
    this.status = status;
    this.retryable = code === "network" || code === "timeout" || code === "server";
  }
}

export type ApiOptions = {
  /** Per-attempt budget. */
  timeoutMs?: number;
  /** Extra attempts after the first. */
  retries?: number;
  /** Overrides VITE_API_BASE. `""` is same-origin. */
  base?: string;
  /** Sent on every attempt. The certificate script passes the owner cookie here. */
  headers?: Record<string, string>;
  /** First backoff; doubles each retry. */
  backoffMs?: number;
  fetch?: typeof fetch;
};

const READ_TIMEOUT_MS = 10_000;
/**
 * Mint outlasts the server's 10s SQLite busy_timeout with slack, so a slow
 * ledger answers before the client gives up.
 */
const MINT_TIMEOUT_MS = 20_000;
const DEFAULT_RETRIES = 2;
const DEFAULT_BACKOFF_MS = 300;

/** Vite inlines this in the app; under Node there is no `env`, so it is "". */
function defaultBase(): string {
  const env = (import.meta as { env?: Record<string, string | undefined> }).env;
  return env?.VITE_API_BASE ?? "";
}

/** The server's own words, or a fixed line per code. Never statusText or the raw body. */
const FALLBACK: Record<ApiErrorCode, string> = {
  network: "The ledger could not be reached.",
  timeout: "The ledger did not answer.",
  client: "The ledger refused the request.",
  server: "The ledger failed to process the request.",
  conflict: "The request conflicts with the ledger.",
  expired: "The pour has lapsed.",
  payment_required: "An unused paid order is required.",
  sample_used: "This browser has already sealed its Sample.",
  checkout_retry_expired: "The checkout attempt has lapsed.",
};

/** The server's own words and a machine-readable error code, if it sent one. */
async function serverBody(res: Response): Promise<{ message?: string; code?: string }> {
  try {
    const body: unknown = await res.json();
    if (typeof body === "object" && body !== null) {
      const b = body as { error?: unknown; code?: unknown };
      return {
        message: typeof b.error === "string" && b.error !== "" ? b.error : undefined,
        code: typeof b.code === "string" && b.code !== "" ? b.code : undefined,
      };
    }
  } catch {
    // Not JSON (a proxy's HTML page, say). Fall back to the fixed line.
  }
  return {};
}

async function failureFor(res: Response): Promise<ApiError> {
  const { message, code } = await serverBody(res);
  const byStatus: ApiErrorCode =
    res.status === 409 ? "conflict" : res.status >= 500 ? "server" : "client";
  const apiCode: ApiErrorCode =
    code === "expired" || code === "conflict" || code === "payment_required" ||
    code === "sample_used" || code === "checkout_retry_expired" ? code : byStatus;
  return new ApiError(apiCode, res.status, message ?? FALLBACK[apiCode]);
}

function isTimeout(e: unknown): boolean {
  return (
    e instanceof DOMException &&
    (e.name === "TimeoutError" || e.name === "AbortError")
  );
}

const sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));

/** Resolves to the successful Response, or throws an ApiError. */
export async function apiFetch(
  path: string,
  init: RequestInit = {},
  opts: ApiOptions = {},
): Promise<Response> {
  const {
    timeoutMs = READ_TIMEOUT_MS,
    retries = DEFAULT_RETRIES,
    base = defaultBase(),
    headers,
    backoffMs = DEFAULT_BACKOFF_MS,
    fetch: doFetch = fetch,
  } = opts;

  let last: ApiError | undefined;
  for (let attempt = 0; attempt <= retries; attempt++) {
    if (attempt > 0) await sleep(backoffMs * 2 ** (attempt - 1));
    try {
      const res = await doFetch(`${base}${path}`, {
        ...init,
        headers: { ...(init.headers as Record<string, string>), ...headers },
        signal: AbortSignal.timeout(timeoutMs),
      });
      if (res.ok) return res;
      last = await failureFor(res);
    } catch (e) {
      last = isTimeout(e)
        ? new ApiError("timeout", 0, FALLBACK.timeout)
        : new ApiError("network", 0, FALLBACK.network);
    }
    if (!last.retryable) break;
  }
  throw last as ApiError;
}

function isObject(x: unknown): x is Record<string, unknown> {
  return typeof x === "object" && x !== null && !Array.isArray(x);
}

/**
 * Hand-written guard over the fields in api/pour/pour.go. A schema library
 * would be a dependency for one struct; this fails loudly if the server's shape
 * drifts, instead of rendering `undefined` onto a certificate.
 */
export function assertPourRecord(x: unknown): asserts x is PourRecord {
  const bad = (field: string): never => {
    throw new ApiError("server", 0, `The ledger returned a malformed record (${field}).`);
  };
  if (!isObject(x)) return bad("record");
  for (const f of ["id", "serial", "batch", "issued"])
    if (typeof x[f] !== "string") bad(f);
  for (const f of [
    "ledgerPosition",
    "tierIndex",
    "amountCents",
    "timestampMs",
    "seed",
    "rarityScore",
    "massGrams",
  ])
    if (typeof x[f] !== "number" || !Number.isFinite(x[f])) bad(f);
  if (!(RARITIES as readonly unknown[]).includes(x.rarity)) bad("rarity");
  if (!Array.isArray(x.violations) || x.violations.some((v) => typeof v !== "string"))
    bad("violations");
  const t = x.telemetry;
  if (!isObject(t)) return bad("telemetry");
  for (const f of ["dropletsLanded", "peakVelocity", "tiltEnergy", "holdMs"])
    if (typeof t[f] !== "number" || !Number.isFinite(t[f])) bad(`telemetry.${f}`);
}

async function jsonBody(res: Response): Promise<unknown> {
  try {
    return await res.json();
  } catch {
    throw new ApiError("server", res.status, "The ledger returned an unreadable answer.");
  }
}

export async function mintPour(req: MintRequest, opts: ApiOptions = {}): Promise<PourRecord> {
  const res = await apiFetch(
    "/api/pours",
    {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(req),
    },
    { timeoutMs: MINT_TIMEOUT_MS, ...opts },
  );
  const record = await jsonBody(res);
  assertPourRecord(record);
  return record;
}

export async function listPours(opts: ApiOptions = {}): Promise<PourRecord[]> {
  const list = await jsonBody(await apiFetch("/api/pours", {}, opts));
  if (!Array.isArray(list))
    throw new ApiError("server", 0, "The ledger returned a malformed listing.");
  list.forEach(assertPourRecord);
  return list;
}

export async function listPourPage(before?: number, opts: ApiOptions = {}): Promise<PourPage> {
  const query = new URLSearchParams({ limit: "60" });
  if (before !== undefined) query.set("before", String(before));
  const page = await jsonBody(await apiFetch(`/api/pours?${query}`, {}, opts));
  if (!isObject(page) || !Array.isArray(page.records))
    throw new ApiError("server", 0, "The ledger returned a malformed page.");
  page.records.forEach(assertPourRecord);
  if (page.nextBefore !== undefined &&
      (!Number.isSafeInteger(page.nextBefore) || page.nextBefore !== page.records.at(-1)?.ledgerPosition))
    throw new ApiError("server", 0, "The ledger returned a malformed page cursor.");
  if (before === undefined || page.summary !== undefined) {
    const summary = page.summary;
    if (!isObject(summary) || typeof summary.count !== "number" || !Number.isSafeInteger(summary.count) || summary.count < page.records.length ||
        typeof summary.totalCents !== "number" || !Number.isSafeInteger(summary.totalCents) || summary.totalCents < 0)
      throw new ApiError("server", 0, "The ledger returned a malformed collection summary.");
  }
  return page as PourPage;
}

export async function getPour(id: string, opts: ApiOptions = {}): Promise<PourRecord> {
  const record = await jsonBody(
    await apiFetch(`/api/pours/${encodeURIComponent(id)}`, {}, opts),
  );
  assertPourRecord(record);
  return record;
}

export async function getConfig(opts: ApiOptions = {}): Promise<ServerConfig> {
  const config = await jsonBody(await apiFetch("/api/config", {}, opts));
  if (!isObject(config) || !Number.isInteger(config.maxTierIndex) ||
      (config.maxTierIndex as number) < 0 || (config.maxTierIndex as number) >= TIERS.length ||
      (config.checkoutMaxTierIndex !== undefined &&
        (!Number.isInteger(config.checkoutMaxTierIndex) || (config.checkoutMaxTierIndex as number) < 0 ||
         (config.checkoutMaxTierIndex as number) >= TIERS.length)) ||
      (config.checkoutTaxExclusive !== undefined && typeof config.checkoutTaxExclusive !== "boolean"))
    throw new ApiError("server", 0, "The ledger returned a malformed configuration.");
  return config as ServerConfig;
}

function checkoutOrder(value: unknown): CheckoutOrder {
  if (!isObject(value) || typeof value.id !== "string" || !Number.isSafeInteger(value.tierIndex) ||
      (value.tierIndex as number) <= 0 || (value.tierIndex as number) >= TIERS.length ||
      !Number.isSafeInteger(value.amountCents) || (value.amountCents as number) <= 0 ||
      !["pending", "paid", "consumed", "expired", "refunded"].includes(String(value.status))) {
    throw new ApiError("server", 0, "The ledger returned an invalid order.");
  }
  return value as CheckoutOrder;
}

export async function getCheckoutBalance(): Promise<CheckoutBalance> {
  const data = await jsonBody(await apiFetch("/api/orders"));
  if (!isObject(data) || typeof data.sampleAvailable !== "boolean" ||
      (data.credits !== undefined && !Array.isArray(data.credits))) {
    throw new ApiError("server", 0, "The ledger returned an invalid checkout balance.");
  }
  return { sampleAvailable: data.sampleAvailable, credits: (data.credits ?? []).map(checkoutOrder) };
}

export async function getCheckoutOrder(id: string): Promise<CheckoutOrder> {
  return checkoutOrder(await jsonBody(await apiFetch(`/api/orders/${encodeURIComponent(id)}`, {}, { retries: 0 })));
}

export async function createCheckout(tierIndex: number, key: string): Promise<{ order: CheckoutOrder; checkoutUrl?: string }> {
  const data = await jsonBody(await apiFetch("/api/orders", {
    method: "POST",
    headers: { "content-type": "application/json", "Idempotency-Key": key },
    body: JSON.stringify({ tierIndex }),
  }));
  if (!isObject(data) || (data.checkoutUrl !== undefined && typeof data.checkoutUrl !== "string")) {
    throw new ApiError("server", 0, "The ledger returned an invalid checkout response.");
  }
  const order = checkoutOrder(data.order);
  if (order.tierIndex !== tierIndex) throw new ApiError("server", 0, "The ledger returned a different tier.");
  if (typeof data.checkoutUrl === "string") {
    const target = URL.canParse(data.checkoutUrl) ? new URL(data.checkoutUrl) : null;
    if (target?.origin !== "https://checkout.stripe.com" || target.username || target.password) {
      throw new ApiError("server", 0, "The ledger returned an invalid checkout destination.");
    }
    return { order, checkoutUrl: target.href };
  }
  return { order };
}
