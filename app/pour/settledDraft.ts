import { TIERS } from '../ceremony/tiers';
import type { MintRequest } from './record';

const KEY = 'molten-pour:settled-draft:v1';

export function readSettledDraft(): MintRequest | null {
  try {
    const raw = window.sessionStorage.getItem(KEY);
    if (!raw) return null;
    const { tierIndex, timestampMs, telemetry, orderId } = JSON.parse(raw) as Partial<MintRequest>;
    if (typeof tierIndex !== 'number' || !Number.isInteger(tierIndex) || tierIndex < 0 || tierIndex >= TIERS.length ||
        typeof timestampMs !== 'number' || !Number.isSafeInteger(timestampMs) || timestampMs <= 0 || !telemetry) return null;
    if (orderId !== undefined && (typeof orderId !== 'string' || !/^mpo_[A-Z2-7]{26}$/.test(orderId))) return null;
    const { dropletsLanded, peakVelocity, tiltEnergy, holdMs } = telemetry;
    if (![dropletsLanded, peakVelocity, tiltEnergy, holdMs].every((value) => Number.isFinite(value) && value >= 0) || holdMs <= 0) return null;
    return { tierIndex, timestampMs, telemetry: { dropletsLanded, peakVelocity, tiltEnergy, holdMs },
      ...(orderId ? { orderId } : {}),
    };
  } catch {
    return null;
  }
}

export function writeSettledDraft(draft: MintRequest | null): void {
  try {
    if (draft) window.sessionStorage.setItem(KEY, JSON.stringify(draft));
    else window.sessionStorage.removeItem(KEY);
  } catch {
    // The current page can still seal the in-memory draft when storage is unavailable.
  }
}
