/**
 * PourScreen.tsx — the ceremony
 *
 * A graduated instrument on the left, a ruled ledger on the right. Hold the
 * vessel to open the stream, lean to steer it, release and let it settle, then
 * seal the pour into a certificate.
 *
 * The vessel is not an illustration of the pour. It IS the pour: app/ceremony/rig.ts
 * counts the blobs the shader draws, and those counts are what gets hashed into
 * the sigil. See the invariants at the top of rig.ts before touching the loop.
 *
 * TWO THINGS RUN AT SIXTY HERTZ AND NEITHER MAY RENDER:
 *
 *   1. The rig steps on its own requestAnimationFrame, independent of WebGL.
 *      The renderer is attached and detached by a callback ref and only ever
 *      draws. A machine that cannot give us a GL context loses the picture and
 *      keeps the pour.
 *   2. The readout is painted straight into DOM nodes through refs — bar widths
 *      via style.width, values via textContent, each guarded by an equality
 *      check. setState fires only on real transitions: a phase change, or a
 *      rarity band change. Driving the bars through state makes the pour stutter
 *      visibly.
 *
 * Register: restrained, institutional, faintly funereal. No celebration, no
 * "Pour again", no mystery-box framing, no flame imagery. If a choice here feels
 * playful, it is wrong.
 */

import { useCallback, useEffect, useRef, useState } from "react";

import { backingSize, createRenderer, type Renderer } from "./metaball";
import {
  createRig,
  FLOOR_Y,
  isSettled,
  MAX_BLOBS,
  resetRig,
  SPOUT_Y,
  stepRig,
  telemetryOf,
} from "./rig";
import { formatConsideration, reachableRarity, TIERS, tierAt } from "./tiers";
import { classify, scoreParts, THRESHOLDS, type Rarity } from "../sigil/rarity";
import { CARD_BORDER, CARD_GROUND, CARD_SHADOW, COLOR, FONT, GRAIN_URL, RARITY_PRESENTATION, RADIUS } from "../design/tokens";
import type { MintRequest } from "../pour/record";
import { writeSettledDraft } from "../pour/settledDraft";

export type Phase = "idle" | "pouring" | "settling" | "settled";

/**
 * The tier row height, and the step the illuminated marker slides by.
 *
 * IMPORTANT: one constant for both. A marker that steps by a different number
 * than the rows are tall drifts a row out of register by the bottom of the
 * table, and it drifts silently.
 */
const ROW_H = 50;

/** How often the readout is repainted. Ten times a second reads as continuous. */
const READOUT_MS = 100;

const HARD_STOP_NOTICE =
  "Hard stop reached at fifteen seconds. The vessel accepts no more.";
const NO_WEBGL_NOTICE =
  "The vessel could not be lit — WebGL is unavailable in this context.";

const PHASE_LABEL: Record<Phase, string> = {
  idle: "Hold to pour",
  pouring: "Stream open",
  settling: "Settling",
  settled: "Stream closed",
};

const NOW_LABEL: Record<Phase, string> = {
  idle: "Selected for disbursement",
  pouring: "Now pouring",
  settling: "Now pouring",
  settled: "Poured · awaiting seal",
};

/** The four components of the rarity score, in weight order. */
const SPEC_ROWS = ["Fill", "Force", "Commitment", "Steadiness"] as const;

/**
 * The ceremony's graduations. They mark the fifteen-second hard stop, NOT
 * volume — the vessel has no volume, only a clock.
 */
const GRADUATIONS = ["15 s —", "12 s —", "9 s —", "6 s —", "3 s —", "0 —"];

const LABEL_11: React.CSSProperties = {
  fontSize: 11,
  textTransform: "uppercase",
  color: COLOR.goldLabel,
};

type Props = {
  active: boolean;
  enabled: boolean;
  tierIndex: number;
  onTierIndex: (index: number) => void;
  tierOptions: number[];
  canPour: boolean;
  orderId?: string;
  paidAmountCents?: number;
  onCheckout?: () => void;
  checkoutBusy: boolean;
  taxExclusive: boolean;
  phase: Phase;
  onPhase: (phase: Phase) => void;
  rarity: Rarity;
  onRarity: (rarity: Rarity) => void;
  notice: string | null;
  onNotice: (notice: string | null) => void;
  sealing: boolean;
  wide: boolean;
  onMint: (request: MintRequest) => void;
};

export function PourScreen({
  active,
  enabled,
  tierIndex,
  onTierIndex,
  tierOptions,
  canPour,
  orderId,
  paidAmountCents,
  onCheckout,
  checkoutBusy,
  taxExclusive,
  phase,
  onPhase,
  rarity,
  onRarity,
  notice,
  onNotice,
  sealing,
  wide,
  onMint,
}: Props) {
  const tier = tierAt(tierIndex);
  const { accent } = RARITY_PRESENTATION[rarity];
  const poured = phase !== "idle";
  const settled = phase === "settled";

  const rigRef = useRef(createRig(tier));
  const rendererRef = useRef<Renderer | null>(null);
  const wakeRef = useRef<() => void>(() => {});
  const rendererCleanupRef = useRef<(() => void) | null>(null);
  const requestRef = useRef<MintRequest | null>(null);
  const canvasElRef = useRef<HTMLCanvasElement | null>(null);

  /**
   * The vessel has no picture, because this context could not give us a GL
   * context.
   *
   * Held apart from the shell's notice on purpose. A standing condition and a
   * transient message are different things: the shell's notice is cleared every
   * time the stream opens, and routing this through it meant the warning
   * vanished the instant the user did the thing it was warning them about.
   */
  const [unlit, setUnlit] = useState(false);

  // Everything the loop reads, held in refs so a frame never depends on a render
  // having happened first.
  const pouringRef = useRef(false);
  const leanRef = useRef(0);
  const startedAtRef = useRef<number | null>(null);
  const startedOrderRef = useRef<string>();
  const liveRef = useRef({
    active, enabled, sealing, canPour, orderId,
    tier,
    tierIndex,
    phase,
    rarity,
    onPhase,
    onRarity,
    onNotice,
  });
  liveRef.current = {
    active, enabled, sealing, canPour, orderId,
    tier,
    tierIndex,
    phase,
    rarity,
    onPhase,
    onRarity,
    onNotice,
  };

  // The nodes the loop writes to directly.
  const elapsedRef = useRef<HTMLSpanElement | null>(null);
  const dropsRef = useRef<HTMLSpanElement | null>(null);
  const scoreRef = useRef<HTMLSpanElement | null>(null);
  const scoreBarRef = useRef<HTMLDivElement | null>(null);
  const specBarRefs = useRef<(HTMLSpanElement | null)[]>([]);
  const specValRefs = useRef<(HTMLSpanElement | null)[]>([]);

  // openStream/closeStream/discard read liveRef.current rather than closing
  // over onPhase/onNotice/onRarity directly, so the empty dependency array
  // below is correct as written — the ref, not these props, is what makes
  // each call see the latest callbacks. Don't add the props as deps; that
  // would just make the identity churn the ref exists to avoid.
  const openStream = useCallback(() => {
    const rig = rigRef.current;
    const { phase: at } = liveRef.current;
    if (!liveRef.current.active || !liveRef.current.enabled || liveRef.current.sealing || document.hidden) return;
    if (at === "settled" || rig.finished || pouringRef.current) return;
    if (startedAtRef.current === null) {
      if (!liveRef.current.canPour) return;
      startedAtRef.current = Date.now();
      startedOrderRef.current = liveRef.current.orderId;
    }
    pouringRef.current = true;
    wakeRef.current();
    if (at !== "pouring") {
      liveRef.current.onPhase("pouring");
      liveRef.current.onNotice(null);
    }
  }, []);

  const closeStream = useCallback(() => {
    if (!pouringRef.current) return;
    pouringRef.current = false;
    // A press can end before the rig has integrated its first frame.
    if (rigRef.current.holdMs === 0) {
      startedAtRef.current = null;
      liveRef.current.onPhase("idle");
      return;
    }
    liveRef.current.onPhase("settling");
    wakeRef.current();
  }, []);

  const discard = useCallback(() => {
    if (liveRef.current.sealing) return;
    requestRef.current = null;
    writeSettledDraft(null);
    pouringRef.current = false;
    startedAtRef.current = null;
    resetRig(rigRef.current);
    wakeRef.current();
    liveRef.current.onPhase("idle");
    liveRef.current.onRarity("Common");
    liveRef.current.onNotice(null);
  }, []);

  // Renderer resources may disappear without discarding the simulation.
  const attachCanvas = useCallback((el: HTMLCanvasElement | null) => {
    rendererCleanupRef.current?.();
    rendererCleanupRef.current = null;
    canvasElRef.current = el;
    if (!el) return;
    const restore = () => {
      rendererRef.current = createRenderer(el, () => wakeRef.current());
      setUnlit(!rendererRef.current);
      wakeRef.current();
    };
    const lost = (event: Event) => {
      event.preventDefault();
      rendererRef.current?.dispose(false);
      rendererRef.current = null;
      setUnlit(true);
    };
    el.addEventListener('webglcontextlost', lost);
    el.addEventListener('webglcontextrestored', restore);
    restore();
    rendererCleanupRef.current = () => {
      el.removeEventListener('webglcontextlost', lost);
      el.removeEventListener('webglcontextrestored', restore);
      rendererRef.current?.dispose();
      rendererRef.current = null;
    };
  }, []);

  /**
   * The pour loop. Started once, on mount, and deliberately not keyed to the
   * tier, the phase or the canvas — restarting it mid-pour would drop the frames
   * the rig is integrating over, and the telemetry would show it.
   */
  useEffect(() => {
    let raf = 0;
    let last = 0;
    let readoutAcc = 0;

    const frame = (now: number) => {
      raf = 0;
      if (!liveRef.current.active || document.hidden) { last = 0; return; }
      const dtMs = last ? Math.min(now - last, 100) : 16;
      last = now;

      const rig = rigRef.current;
      const canvas = canvasElRef.current;
      if (!canvas) return;
      const { width, height } = rendererRef.current ?? backingSize(canvas);

      const wasFinished = rig.finished;
      stepRig(
        rig,
        {
          pouring: pouringRef.current,
          lean: leanRef.current,
          tier: liveRef.current.tier,
        },
        dtMs,
        width,
        height,
      );
      rendererRef.current?.draw(rig);

      // The hard stop closes the stream on the ceremony's behalf. The rig
      // enforces it too, so this is the announcement rather than the mechanism.
      if (rig.finished && !wasFinished) {
        if (pouringRef.current) {
          pouringRef.current = false;
          liveRef.current.onPhase("settling");
        }
        liveRef.current.onNotice(HARD_STOP_NOTICE);
      }

      const justSettled = liveRef.current.phase === "settling" && isSettled(rig, pouringRef.current);
      if (justSettled) {
        if (startedAtRef.current !== null && requestRef.current === null) {
          requestRef.current = {
            tierIndex: liveRef.current.tierIndex,
            timestampMs: startedAtRef.current,
            orderId: startedOrderRef.current,
            telemetry: telemetryOf(rig),
          };
          writeSettledDraft(requestRef.current);
        }
        liveRef.current.onPhase("settled");
      }

      const easing = Object.entries(liveRef.current.tier.feel).some(
        ([name, value]) => Math.abs(rig.feel[name as keyof typeof rig.feel] - value) > 0.001,
      );
      if (pouringRef.current || rig.alive > 0 || easing) raf = requestAnimationFrame(frame);
      else last = 0;

      readoutAcc += dtMs;
      if (readoutAcc >= READOUT_MS || !raf || justSettled) {
        readoutAcc = 0;
        paintReadout();
      }
    };

    /** Straight to the DOM. Nothing in here may call setState unconditionally. */
    const paintReadout = () => {
      const rig = rigRef.current;
      const telemetry = telemetryOf(rig);
      const parts = scoreParts(telemetry, liveRef.current.tierIndex);

      const text = (node: HTMLElement | null, value: string) => {
        if (node && node.textContent !== value) node.textContent = value;
      };
      const width = (node: HTMLElement | null, permille: number) => {
        const value = `${(permille / 10).toFixed(1)}%`;
        if (node && node.style.width !== value) node.style.width = value;
      };

      text(elapsedRef.current, `${(rig.holdMs / 1000).toFixed(2)} s`);
      text(
        dropsRef.current,
        `${rig.dropletsLanded} drops · ${rig.alive}/${MAX_BLOBS}`,
      );

      const values = [
        String(telemetry.dropletsLanded),
        String(Math.round(telemetry.peakVelocity)),
        `${(rig.holdMs / 1000).toFixed(1)}s`,
        `${(parts.steadiness / 10).toFixed(0)}%`,
      ];
      const permilles = [
        parts.fill,
        parts.force,
        parts.commitment,
        parts.steadiness,
      ];
      for (let i = 0; i < SPEC_ROWS.length; i++) {
        width(specBarRefs.current[i], permilles[i]);
        text(specValRefs.current[i], values[i]);
      }

      text(scoreRef.current, `${parts.score} / 1000`);
      width(scoreBarRef.current, parts.score);

      // The one genuine transition in here: a new band recolours every accent on
      // the page, so it has to be state.
      const band = classify(telemetry, liveRef.current.tierIndex);
      if (band !== liveRef.current.rarity) liveRef.current.onRarity(band);
    };

    const wake = () => {
      if (!raf && liveRef.current.active && !document.hidden) raf = requestAnimationFrame(frame);
    };
    wakeRef.current = wake;
    const suspend = () => { closeStream(); last = 0; };
    const visibility = () => { suspend(); if (!document.hidden) wake(); };
    window.addEventListener('blur', suspend);
    document.addEventListener('visibilitychange', visibility);
    wake();
    return () => {
      cancelAnimationFrame(raf);
      wakeRef.current = () => {};
      window.removeEventListener('blur', suspend);
      document.removeEventListener('visibilitychange', visibility);
    };
  }, []);

  useEffect(() => {
    if (!active) closeStream();
    wakeRef.current();
  }, [active, tierIndex, closeStream]);

  // Real device tilt where available; pointer steering covers unsupported or
  // denied sensors. Permission requests run on click, after touch activation.
  useEffect(() => {
    const orientation = window.DeviceOrientationEvent as (typeof DeviceOrientationEvent & {
      requestPermission?: () => Promise<"granted" | "denied" | "default">;
    }) | undefined;
    if (!orientation) return;

    const onOrient = (e: DeviceOrientationEvent) => {
      if (typeof e.gamma === "number")
        leanRef.current = Math.max(-1, Math.min(1, e.gamma / 45));
    };
    let attached = false;
    let disposed = false;
    const attach = () => {
      if (disposed || attached) return;
      attached = true;
      window.addEventListener("deviceorientation", onOrient);
    };

    const onFirstGesture = async () => {
      window.removeEventListener("click", onFirstGesture);
      try {
        if (await orientation.requestPermission?.() === "granted") attach();
      } catch {
        // Denied or unavailable: continue with pointer steering.
      }
    };
    if (typeof orientation.requestPermission === "function") {
      window.addEventListener("click", onFirstGesture);
    } else {
      attach();
    }

    return () => {
      disposed = true;
      window.removeEventListener("click", onFirstGesture);
      if (attached) window.removeEventListener("deviceorientation", onOrient);
    };
  }, []);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!active || !enabled || sealing || checkoutBusy || phase !== "idle" ||
          (e.key !== "ArrowUp" && e.key !== "ArrowDown")) return;
      e.preventDefault();
      const at = tierOptions.indexOf(tierIndex);
      const step = e.key === "ArrowDown" ? 1 : tierOptions.length - 1;
      onTierIndex(tierOptions[(at + step) % tierOptions.length]);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [active, enabled, sealing, checkoutBusy, phase, tierIndex, onTierIndex, tierOptions]);

  const buying = phase === "idle" && onCheckout !== undefined;
  const actionReady = buying ? enabled && !checkoutBusy : settled && !sealing && requestRef.current !== null;

  const stageHeight = wide ? "min(68vh, 700px)" : "min(58vh, 520px)";

  return (
    <div
      style={{
        display: "grid",
        gap: "clamp(26px, 3vw, 44px)",
        alignItems: "start",
        justifyContent: "center",
        gridTemplateColumns: wide
          ? "minmax(0, auto) minmax(380px, 480px)"
          : "minmax(0, 1fr)",
      }}
    >
      {/* ── The vessel ─────────────────────────────────────────────────────── */}
      <div
        style={{
          position: "relative",
          justifySelf: "center",
          display: "flex",
          alignItems: "stretch",
          gap: 14,
          minWidth: 0,
          maxWidth: "100%",
          boxSizing: "border-box",
          padding: "18px 18px 18px 14px",
          border: `1px solid ${CARD_BORDER}`,
          borderRadius: RADIUS.panel,
          background: CARD_GROUND,
          boxShadow: `${CARD_SHADOW}, 0 0 140px 0 rgba(201,146,46,.06)`,
        }}
      >
        <div
          aria-hidden="true"
          style={{
            display: "flex",
            flexDirection: "column",
            justifyContent: "space-between",
            height: stageHeight,
            padding: "2px 0",
            fontSize: 11,
            letterSpacing: "1.6px",
            color: COLOR.goldFaint,
            textAlign: "right",
            fontVariantNumeric: "tabular-nums",
          }}
        >
          {GRADUATIONS.map((g) => (
            <span key={g}>{g}</span>
          ))}
        </div>

        <div
          role="button"
          tabIndex={0}
          aria-label="Hold to pour"
          aria-pressed={phase === "pouring"}
          aria-disabled={!enabled || !canPour || sealing || settled}
          onBlur={closeStream}
          onPointerDown={(e) => {
            // Captured so a drag that leaves the stage still steers the stream
            // rather than silently closing it.
            try {
              e.currentTarget.setPointerCapture(e.pointerId);
            } catch {
              // Not every pointer can be captured; the pour does not depend on it.
            }
            openStream();
          }}
          onPointerUp={closeStream}
          onPointerLeave={closeStream}
          onPointerCancel={closeStream}
          onPointerMove={(e) => {
            if (!pouringRef.current) return;
            const box = e.currentTarget.getBoundingClientRect();
            leanRef.current = Math.max(
              -1,
              Math.min(1, ((e.clientX - box.left) / box.width - 0.5) * 2),
            );
          }}
          onKeyDown={(e) => {
            if (e.key === " " || e.key === "Enter") {
              e.preventDefault();
              openStream();
            }
          }}
          onKeyUp={(e) => {
            if (e.key === " " || e.key === "Enter") closeStream();
          }}
          style={{
            position: "relative",
            aspectRatio: "9 / 16",
            height: stageHeight,
            width: "auto",
            minWidth: 0,
            maxWidth: "100%",
            background: COLOR.panel,
            border: `1px solid ${phase === "pouring" ? COLOR.tickStage : COLOR.ruleStage}`,
            borderRadius: RADIUS.stage,
            // The card carries the bloom now; the stage keeps only its rim.
            boxShadow: "inset 0 0 0 1px rgba(12,7,15,.9)",
            overflow: "hidden",
            touchAction: "none",
            userSelect: "none",
            cursor: settled ? "default" : "pointer",
            transition: "border-color .4s linear",
          }}
        >
          <canvas
            ref={attachCanvas}
            style={{ display: "block", width: "100%", height: "100%" }}
          />

          {/* Everything below this line is instrument marking, and none of it may
              take a pointer event away from the vessel. */}
          <div
            style={{
              position: "absolute",
              inset: 0,
              pointerEvents: "none",
              opacity: 0.16,
              mixBlendMode: "overlay",
              backgroundImage: GRAIN_URL,
            }}
          />
          <div
            style={{
              position: "absolute",
              inset: 0,
              pointerEvents: "none",
              boxShadow: "inset 0 0 100px 34px rgba(10,6,13,.8)",
            }}
          />

          {/* The spout and pool callouts read their positions from the rig, so a
              label can never end up naming a line the fluid does not use. */}
          <Callout label="Spout" top={SPOUT_Y} ruleFirst />
          <Callout label="Pool line" top={FLOOR_Y} />

          {(["top", "bottom"] as const).map((v) =>
            (["left", "right"] as const).map((h) => {
              // The outer corner — the one facing the stage's own corner —
              // rounds with the stage's radius.
              const outerCorner =
                v === "top"
                  ? h === "left"
                    ? "borderTopLeftRadius"
                    : "borderTopRightRadius"
                  : h === "left"
                    ? "borderBottomLeftRadius"
                    : "borderBottomRightRadius";
              return (
                <div
                  key={`${v}-${h}`}
                  aria-hidden="true"
                  style={{
                    position: "absolute",
                    [v]: 10,
                    [h]: 10,
                    width: 14,
                    height: 14,
                    pointerEvents: "none",
                    [v === "top" ? "borderTop" : "borderBottom"]:
                      `1px solid ${COLOR.tickStage}`,
                    [h === "left" ? "borderLeft" : "borderRight"]:
                      `1px solid ${COLOR.tickStage}`,
                    [outerCorner]: 4,
                  }}
                />
              );
            }),
          )}

          <div
            style={{
              position: "absolute",
              left: 0,
              right: 0,
              top: "46%",
              pointerEvents: "none",
              display: "flex",
              justifyContent: "center",
              opacity: settled ? 0.5 : 1,
            }}
          >
            <span
              style={{
                padding: "8px 16px",
                borderRadius: RADIUS.pill,
                border: "1px solid rgba(245,214,122,.28)",
                background: "rgba(10,6,13,.55)",
                fontSize: 11,
                letterSpacing: "3.4px",
                textTransform: "uppercase",
                color: COLOR.goldHot,
                textShadow: `0 0 20px ${COLOR.shadeStrong}`,
                whiteSpace: "nowrap",
              }}
            >
              {PHASE_LABEL[phase]}
            </span>
          </div>

          <div
            style={{
              position: "absolute",
              left: 0,
              right: 0,
              bottom: 0,
              pointerEvents: "none",
              display: "flex",
              justifyContent: "space-between",
              alignItems: "center",
              gap: 10,
              padding: "16px 28px 14px",
              flexWrap: "wrap",
              ...LABEL_11,
              letterSpacing: "1.8px",
              background: `linear-gradient(to top, ${COLOR.shadeStrong}, transparent)`,
            }}
          >
            <span
              ref={elapsedRef}
              style={{
                whiteSpace: "nowrap",
                fontVariantNumeric: "tabular-nums",
              }}
            >
              0.00 s
            </span>
            <span
              ref={dropsRef}
              style={{
                whiteSpace: "nowrap",
                fontVariantNumeric: "tabular-nums",
              }}
            >
              0 drops · 0/{MAX_BLOBS}
            </span>
          </div>
        </div>
      </div>

      {/* ── The ledger ─────────────────────────────────────────────────────── */}
      <div
        style={{
          display: "flex",
          flexDirection: "column",
          gap: 24,
          minWidth: 0,
          containerType: "inline-size",
          containerName: "ledger",
        }}
      >
        <div
          style={{
            padding: "16px 16px 10px",
            border: `1px solid ${CARD_BORDER}`,
            borderRadius: RADIUS.panel,
            background: CARD_GROUND,
            boxShadow: CARD_SHADOW,
          }}
        >
          <div
            style={{
              display: "flex",
              justifyContent: "space-between",
              alignItems: "baseline",
              ...LABEL_11,
              letterSpacing: "3.2px",
              padding: "0 12px 12px",
              borderBottom: `1px solid ${COLOR.ruleDisabled}`,
            }}
          >
            <span>Tier</span>
            <span>Consideration</span>
          </div>

          <div style={{ position: "relative", paddingTop: 6 }}>
            {/* The marker. Contained by the card, so the illuminated row reads
                as a highlight in the register rather than a rule in the margin. */}
            <div
              style={{
                position: "absolute",
                left: 0,
                right: 0,
                top: 6,
                height: ROW_H,
                pointerEvents: "none",
                borderRadius: RADIUS.row,
                background:
                  "linear-gradient(90deg, rgba(201,146,46,.2), rgba(201,146,46,.04) 75%)",
                boxShadow:
                  "inset 0 0 0 1px rgba(245,214,122,.28), 0 0 26px -6px rgba(245,214,122,.3)",
                transform: `translateY(${tierIndex * ROW_H}px)`,
                transition: "transform .45s cubic-bezier(.22,1,.36,1)",
              }}
            />

            {TIERS.map((t) => {
              const selected = t.index === tierIndex;
              const withdrawn = !tierOptions.includes(t.index);
              return (
                <button
                  key={t.index}
                  type="button"
                  className="mp-tier-row"
                  disabled={!enabled || poured || withdrawn || sealing || checkoutBusy}
                  aria-disabled={withdrawn || undefined}
                  onClick={() => onTierIndex(t.index)}
                  style={{
                    position: "relative",
                    display: "flex",
                    width: "100%",
                    height: ROW_H,
                    alignItems: "center",
                    gap: 12,
                    padding: "0 12px",
                    background: "transparent",
                    border: 0,
                    borderRadius: RADIUS.row,
                    color: selected ? COLOR.goldCream : COLOR.goldLabel,
                    fontFamily: FONT.instrument,
                    textAlign: "left",
                    // The tier is fixed the moment the stream opens.
                    cursor: poured || withdrawn ? "not-allowed" : "pointer",
                    opacity: withdrawn ? 0.3 : poured && !selected ? 0.35 : 1,
                    transition: "color .2s, opacity .3s",
                  }}
                >
                  <span
                    style={{
                      fontSize: 11,
                      letterSpacing: "1.6px",
                      color: COLOR.goldFaint,
                      fontVariantNumeric: "tabular-nums",
                    }}
                  >
                    {String(t.index + 1).padStart(2, "0")}
                  </span>
                  <span
                    style={{
                      fontSize: 12,
                      letterSpacing: "2.8px",
                      textTransform: "uppercase",
                      whiteSpace: "nowrap",
                    }}
                  >
                    {t.name}
                  </span>
                  <span
                    aria-hidden="true"
                    style={{
                      flex: 1,
                      minWidth: 12,
                      height: 1,
                      pointerEvents: "none",
                      background: `repeating-linear-gradient(90deg, ${COLOR.ruleActive} 0 1px, transparent 1px 5px)`,
                    }}
                  />
                  {/* What this tier can reach at best, computed from the real
                      clamp and classifier — so Sample reads as its own ceiling
                      rather than a broken Full Pour. */}
                  <span
                    style={{
                      fontSize: 10.5,
                      letterSpacing: "1.4px",
                      textTransform: "uppercase",
                      color: COLOR.goldFaint,
                      whiteSpace: "nowrap",
                      padding: "3px 7px",
                      border: `1px solid ${COLOR.ruleRow}`,
                      borderRadius: RADIUS.chip,
                    }}
                  >
                    to {reachableRarity(t.index)}
                  </span>
                  <span
                    style={{
                      fontFamily: FONT.display,
                      fontSize: 17,
                      letterSpacing: ".2px",
                      fontVariantNumeric: "tabular-nums",
                      whiteSpace: "nowrap",
                      minWidth: 76,
                      textAlign: "right",
                    }}
                  >
                    {/* A withdrawn tier keeps its row and loses its price: the
                        schedule is a register, and a line ruled out still
                        belongs on it. */}
                    {withdrawn ? "Withdrawn" : formatConsideration(t.amountCents)}
                  </span>
                </button>
              );
            })}
          </div>
        </div>

        <div
          style={{
            display: "flex",
            flexDirection: "column",
            gap: 18,
            padding: "20px 22px 22px",
            border: `1px solid ${CARD_BORDER}`,
            borderRadius: RADIUS.panel,
            background: CARD_GROUND,
          }}
        >
          {/* The card's head: now pouring, the tier, the note. The sections
              below it are separated from it and from each other by rules. */}
          <div style={{ display: "flex", flexDirection: "column", gap: 14 }}>
            <span style={{ ...LABEL_11, letterSpacing: "3.2px" }}>
              {NOW_LABEL[phase]}
            </span>
            <div
              style={{
                display: "flex",
                alignItems: "baseline",
                flexWrap: "wrap",
                justifyContent: "space-between",
                gap: 16,
              }}
            >
              <span
                style={{
                  fontFamily: FONT.display,
                  fontSize: "clamp(30px, 3.4vw, 42px)",
                  lineHeight: 0.92,
                  color: COLOR.goldCream,
                }}
              >
                {tier.name}
              </span>
              <span
                style={{
                  fontFamily: FONT.display,
                  fontSize: "clamp(30px, 3.4vw, 42px)",
                  lineHeight: 0.92,
                  color: COLOR.bronze,
                  fontVariantNumeric: "tabular-nums",
                }}
              >
                {formatConsideration(paidAmountCents ?? tier.amountCents)}
              </span>
            </div>
            <p
              style={{
                margin: 0,
                fontFamily: FONT.display,
                fontStyle: "italic",
                fontSize: 17,
                lineHeight: 1.45,
                color: COLOR.goldLabel,
                textWrap: "pretty",
              }}
            >
              {tier.note}
            </p>
          </div>

        {/* The spec sheet: the four components of the score, in weight order.
            Painted from the loop; never rendered from state. */}
        <div
          style={{
            display: "flex",
            flexDirection: "column",
            gap: 13,
            borderTop: `1px solid ${COLOR.ruleFooter}`,
            paddingTop: 18,
          }}
        >
          {SPEC_ROWS.map((label, i) => (
            <div
              key={label}
              style={{
                display: "grid",
                gridTemplateColumns: "104px 1fr 56px",
                alignItems: "center",
                gap: 12,
              }}
            >
              <span style={{ ...LABEL_11, letterSpacing: "2.2px" }}>
                {label}
              </span>
              <span
                style={{
                  position: "relative",
                  display: "block",
                  height: 6,
                  borderRadius: 3,
                  background: "rgba(201,146,46,.1)",
                  overflow: "hidden",
                }}
              >
                <span
                  ref={(el) => {
                    specBarRefs.current[i] = el;
                  }}
                  style={{
                    position: "absolute",
                    left: 0,
                    top: 0,
                    bottom: 0,
                    width: 0,
                    borderRadius: 3,
                    background: `linear-gradient(90deg, ${COLOR.goldLabel}, ${COLOR.goldHot})`,
                    boxShadow: "0 0 12px rgba(245,214,122,.45)",
                  }}
                />
              </span>
              <span
                ref={(el) => {
                  specValRefs.current[i] = el;
                }}
                style={{
                  fontSize: 11,
                  letterSpacing: "1.2px",
                  color: COLOR.goldBody,
                  fontVariantNumeric: "tabular-nums",
                  textAlign: "right",
                }}
              >
                0
              </span>
            </div>
          ))}
        </div>

        <div
          style={{
            display: "flex",
            flexDirection: "column",
            gap: 11,
            borderTop: `1px solid ${COLOR.ruleFooter}`,
            paddingTop: 18,
          }}
        >
          <div
            style={{
              display: "flex",
              justifyContent: "space-between",
              alignItems: "baseline",
              ...LABEL_11,
              letterSpacing: "2.2px",
            }}
          >
            <span>Classification</span>
            <span
              ref={scoreRef}
              style={{ fontVariantNumeric: "tabular-nums", color: COLOR.goldCream }}
            >
              0 / 1000
            </span>
          </div>
          <div
            style={{
              position: "relative",
              height: 8,
              borderRadius: 4,
              background: "rgba(201,146,46,.1)",
            }}
          >
            <div
              ref={scoreBarRef}
              style={{
                position: "absolute",
                left: 0,
                top: 0,
                bottom: 0,
                width: 0,
                borderRadius: 4,
                background: `linear-gradient(90deg, ${COLOR.goldLabel}, ${accent})`,
                boxShadow: "0 0 14px rgba(245,214,122,.4)",
              }}
            />
            {/* Derived from the thresholds themselves. A re-tuned band moves its
                own tick; a hardcoded percentage here would quietly lie. */}
            {[THRESHOLDS.uncommon, THRESHOLDS.rare, THRESHOLDS.singular].map(
              (t) => (
                <span
                  key={t}
                  aria-hidden="true"
                  style={{
                    position: "absolute",
                    top: -3,
                    bottom: -3,
                    left: `${t / 10}%`,
                    width: 1,
                    background: COLOR.ruleEnabled,
                  }}
                />
              ),
            )}
          </div>
          {/* Each label sits under its own threshold tick rather than sharing
              the row's edges — space-between drifts the moment a threshold
              moves. */}
          <div
            className="mp-classification-labels"
            style={{
              position: "relative",
              height: 14,
              fontSize: 10.5,
              letterSpacing: "1.4px",
              textTransform: "uppercase",
              color: COLOR.goldFaint,
            }}
          >
            <span style={{ position: "absolute", left: 0, top: 0, whiteSpace: "nowrap" }}>Common</span>
            <span
              style={{
                position: "absolute",
                left: `${THRESHOLDS.uncommon / 10}%`,
                top: 0,
                transform: "translateX(-50%)",
                whiteSpace: "nowrap",
              }}
            >
              Uncommon
            </span>
            <span
              style={{
                position: "absolute",
                left: `${((THRESHOLDS.rare + THRESHOLDS.singular) / 2) / 10}%`,
                top: 0,
                transform: "translateX(-50%)",
                whiteSpace: "nowrap",
              }}
            >
              Rare
            </span>
            <span style={{ position: "absolute", right: 0, top: 0, whiteSpace: "nowrap" }}>Singular</span>
          </div>
        </div>

        {/* One band, two sources. A transient notice — the hard stop, a failed
            seal — speaks over the standing one, which comes back when it clears. */}
        {(notice ?? (unlit ? NO_WEBGL_NOTICE : null)) && (
          <div
            role="alert"
            style={{
              padding: "12px 14px",
              border: `1px solid ${COLOR.tickMid}`,
              borderRadius: RADIUS.row,
              display: "flex",
              flexDirection: "column",
              gap: 5,
            }}
          >
            <span
              style={{
                fontSize: 11,
                letterSpacing: "2.8px",
                textTransform: "uppercase",
                color: COLOR.goldHot,
              }}
            >
              Notice
            </span>
            <span
              style={{
                fontSize: 12,
                letterSpacing: "1.2px",
                color: COLOR.goldLabel,
                textWrap: "pretty",
              }}
            >
              {notice ?? NO_WEBGL_NOTICE}
            </span>
          </div>
        )}

        <div
          style={{
            display: "flex",
            gap: 12,
            paddingBottom: 8,
            flexWrap: "wrap",
            borderTop: `1px solid ${COLOR.ruleFooter}`,
            paddingTop: 18,
          }}
        >
          <button
            type="button"
            disabled={!actionReady}
            onClick={() => {
              if (buying && actionReady) onCheckout?.();
              else if (actionReady && requestRef.current) onMint(requestRef.current);
            }}
            style={{
              position: "relative",
              flex: "1 1 200px",
              minWidth: 0,
              padding: "16px 12px",
              background: settled || buying
                ? "linear-gradient(180deg, rgba(245,214,122,.18), rgba(201,146,46,.08))"
                : "transparent",
              border: `1px solid ${settled || buying ? accent : COLOR.ruleRow}`,
              borderRadius: RADIUS.button,
              boxShadow: settled ? "0 0 30px -8px rgba(245,214,122,.45)" : "none",
              color: settled || buying ? COLOR.goldCream : COLOR.goldFaint,
              fontFamily: FONT.instrument,
              fontSize: 11,
              letterSpacing: "3px",
              textTransform: "uppercase",
              cursor: actionReady ? "pointer" : "not-allowed",
              transition: "background .3s, border-color .3s, color .3s, box-shadow .3s",
            }}
          >
            {buying
              ? checkoutBusy ? "Checking payment…" : `Checkout · ${formatConsideration(tier.amountCents)}${taxExclusive ? " + tax" : ""}`
              : sealing
                ? "Disbursing…"
              : phase === "settling"
                ? "Settling…"
                : phase === "pouring"
                  ? "Stream open"
                  : settled
                    ? `Complete disbursement · ${rarity}`
                    : "Complete disbursement"}
          </button>
          {poured && (
            <button
              type="button"
              onClick={discard}
              disabled={sealing}
              style={{
                padding: "17px 20px",
                background: "transparent",
                border: `1px solid ${COLOR.ruleStage}`,
                borderRadius: RADIUS.button,
                color: COLOR.goldLabel,
                fontFamily: FONT.instrument,
                fontSize: 11,
                letterSpacing: "2.4px",
                textTransform: "uppercase",
                cursor: "pointer",
              }}
            >
              Discard
            </button>
          )}
        </div>
        </div>
      </div>
    </div>
  );
}

/** A dashed rule and a label, naming one of the two lines the rig actually uses. */
function Callout({
  label,
  top,
  ruleFirst = false,
}: {
  label: string;
  top: number;
  ruleFirst?: boolean;
}) {
  const rule = (
    <span
      style={{
        flex: 1,
        height: 1,
        background:
          "repeating-linear-gradient(90deg, rgba(245,214,122,.3) 0 3px, transparent 3px 8px)",
      }}
    />
  );
  return (
    <div
      aria-hidden="true"
      style={{
        position: "absolute",
        left: 0,
        right: 0,
        top: `${top * 100}%`,
        pointerEvents: "none",
        display: "flex",
        alignItems: "center",
        gap: 8,
        padding: "0 14px",
      }}
    >
      {ruleFirst && rule}
      <span
        style={{
          fontSize: 11,
          letterSpacing: "2px",
          textTransform: "uppercase",
          color: "rgba(245,214,122,.72)",
          whiteSpace: "nowrap",
        }}
      >
        {label}
      </span>
      {!ruleFirst && rule}
    </div>
  );
}
