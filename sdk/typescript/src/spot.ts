/**
 * Spot sandboxes: cheaper capacity that can be reclaimed at any time.
 *
 * A Spot sandbox is warned before it is stopped: first an early risk warning,
 * then a notice about two minutes before the deadline, when every process in it
 * is sent SIGTERM. It cannot be paused, forked, snapshotted or resumed, and is
 * never moved: once stopped it is gone, so write out anything worth keeping.
 */

/**
 * The metadata key Spot rides in: the E2B SDK cannot send the create body's
 * `capacity` (an Anona extension), so the gateway also reads it here. A Spot
 * sandbox's own metadata carries it too, which is what `isSpot` reads.
 */
export const SPOT_METADATA_KEY = "anona.capacity";
export const INTERRUPTION_METADATA_KEY = "anona.interruption";
export const INTERRUPTION_SINCE_METADATA_KEY = "anona.interruption_since";
export const INTERRUPT_AT_METADATA_KEY = "anona.interrupt_at";

/** `risk`: the capacity may be reclaimed soon. `notice`: it will be stopped at `interruptAt`. */
export type InterruptionLevel = "risk" | "notice";

/** A Spot sandbox's warning state; `level` is null when there is none. */
export interface Interruption {
  level: InterruptionLevel | null;
  /** When the current level was first reached. */
  since: Date | null;
  /** When the sandbox will be stopped (only at `notice`). */
  interruptAt: Date | null;
}

/** Anything with sandbox metadata, such as `await sbx.getInfo()`, or the metadata itself. */
export type MetadataSource = { metadata?: Record<string, string> | null } | Record<string, string> | null | undefined;

/**
 * Sandbox create options asking for Spot capacity:
 * `Sandbox.create("base", withSpot({ timeoutMs: 600_000 }))`. Composes with
 * `withSize`. Not with `autoPause`; without Spot capacity free the create fails
 * rather than running on on-demand capacity.
 */
export function withSpot<T extends object = {}>(opts?: T): T & { metadata: Record<string, string> } {
  // T is any create-options object (timeoutMs, envs, ...), as for withSize.
  const base = (opts ?? {}) as T & { metadata?: Record<string, string> };
  return { ...base, metadata: { ...(base.metadata ?? {}), [SPOT_METADATA_KEY]: "spot" } };
}

function metadataOf(source: MetadataSource): Record<string, string> {
  if (!source) return {};
  const md = (source as { metadata?: unknown }).metadata;
  if (md !== undefined) return md && typeof md === "object" ? (md as Record<string, string>) : {};
  return source as Record<string, string>;
}

function time(v: string | undefined): Date | null {
  if (!v) return null;
  const d = new Date(v);
  return Number.isNaN(d.getTime()) ? null : d;
}

/** Whether a sandbox (its info or metadata) runs on Spot capacity. */
export function isSpot(source: MetadataSource): boolean {
  return metadataOf(source)[SPOT_METADATA_KEY] === "spot";
}

/**
 * The Spot warning state from a sandbox's info or metadata:
 * `interruption(await sbx.getInfo())`. Fetch fresh info to see the current state.
 */
export function interruption(source: MetadataSource): Interruption {
  const md = metadataOf(source);
  const level = md[INTERRUPTION_METADATA_KEY];
  if (level !== "risk" && level !== "notice") return { level: null, since: null, interruptAt: null };
  return {
    level,
    since: time(md[INTERRUPTION_SINCE_METADATA_KEY]),
    interruptAt: time(md[INTERRUPT_AT_METADATA_KEY]),
  };
}
