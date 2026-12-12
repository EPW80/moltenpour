const ORDER_ID = /^mpo_[A-Z2-7]{26}$/;
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
const attempts = new Map<number, string>();

function keyFor(tierIndex: number): string {
  return `molten-pour:checkout:${tierIndex}`;
}

/** Reuse a purchase key when the browser never received the Checkout session. */
export function checkoutKey(tierIndex: number): string {
  const existing = attempts.get(tierIndex);
  if (existing) return existing;
  let stored: string | null = null;
  try { stored = window.sessionStorage.getItem(keyFor(tierIndex)); } catch { /* memory fallback */ }
  const key = stored && UUID.test(stored) ? stored : crypto.randomUUID();
  attempts.set(tierIndex, key);
  try { window.sessionStorage.setItem(keyFor(tierIndex), key); } catch { /* memory fallback */ }
  return key;
}

export function clearCheckoutKey(tierIndex: number): void {
  attempts.delete(tierIndex);
  try { window.sessionStorage.removeItem(keyFor(tierIndex)); } catch { /* memory fallback */ }
}

export function readCheckoutReturn(): { id: string; cancelled: boolean } | null {
  const query = new URLSearchParams(window.location.search);
  const outcome = query.get("checkout");
  const id = query.get("order");
  if ((outcome !== "success" && outcome !== "cancel") || !id || !ORDER_ID.test(id)) return null;
  return { id, cancelled: outcome === "cancel" };
}

export function clearCheckoutReturn(): void {
  const url = new URL(window.location.href);
  url.searchParams.delete("checkout");
  url.searchParams.delete("order");
  window.history.replaceState(window.history.state, "", url);
}
