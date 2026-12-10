/**
 * Sandboxes on your tailnet. Connect Tailscale for the team first (dashboard,
 * or `anona-compute integrations tailscale connect`); a create with
 * `tailscale: true` then joins the sandbox to the tailnet, and a create
 * without it connected is refused.
 */

/**
 * The metadata key a join is requested in: the E2B SDK cannot send the create
 * body's `tailscale` (an Anona extension), so the gateway also reads it here.
 */
export const TAILSCALE_METADATA_KEY = "anona.tailscale";
/** Where a sandbox's own metadata reports its membership (`joining`, `joined`, `failed` or `off`). */
export const TAILSCALE_STATE_METADATA_KEY = "anona.tailscale.state";
export const TAILSCALE_IP_METADATA_KEY = "anona.tailscale.ip";

/** A sandbox's tailnet membership; `state` is null when it has none. */
export interface TailscaleStatus {
  state: "joining" | "joined" | "failed" | "off" | null;
  /** Its tailnet address once joined. */
  ip: string | null;
}

/**
 * Sandbox create options asking to join the tailnet:
 * `Sandbox.create("base", withTailscale({ timeoutMs: 600_000 }))`. Composes
 * with `withSize` and `withSpot`. `Sandbox.create("base", { tailscale: true })`
 * does the same.
 */
export function withTailscale<T extends object = {}>(opts?: T): T & { metadata: Record<string, string> } {
  const base = (opts ?? {}) as T & { metadata?: Record<string, string> };
  return { ...base, metadata: { ...(base.metadata ?? {}), [TAILSCALE_METADATA_KEY]: "true" } };
}

/** The tailnet membership from a sandbox's info or metadata: `tailscaleStatus(await sbx.getInfo())`. */
export function tailscaleStatus(
  source: { metadata?: Record<string, string> | null } | Record<string, string> | null | undefined,
): TailscaleStatus {
  if (!source) return { state: null, ip: null };
  const raw = (source as { metadata?: unknown }).metadata;
  const md = (raw !== undefined ? raw : source) as Record<string, string> | null;
  const state = md?.[TAILSCALE_STATE_METADATA_KEY];
  return {
    state: state === "joining" || state === "joined" || state === "failed" || state === "off" ? state : null,
    ip: md?.[TAILSCALE_IP_METADATA_KEY] || null,
  };
}
