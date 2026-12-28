// updateNetwork that refuses settings it would silently drop, and sends Anona's two ingress settings.
//
// The stock e2b SDK builds the update body from the egress fields alone and drops every other key without a
// word. An update replaces the whole outbound policy, so updateNetwork({ allowPublicTraffic: false }) sent an
// empty policy: it cleared the sandbox's allow and deny lists and left it public, the opposite of what was asked.
import { type ConnectionConfig, InvalidArgumentError, type SandboxNetworkUpdate } from "e2b";

import { checkNetwork, E2B_KEYS, refuseUnknown } from "./guard.js";
import { putJson, type RequestOpts } from "./http.js";

/** What the stock SDK sends (SandboxNetworkUpdate). */
export const E2B_NETWORK_KEYS: readonly string[] = E2B_KEYS.SandboxNetworkUpdate;
/** Anona's ingress settings. An update that holds only these leaves the outbound policy as it is. */
export const ANONA_NETWORK_KEYS: readonly string[] = ["allowPublicTraffic", "maskRequestHost"];

/** A network update: the stock SDK's fields, or Anona's ingress settings in a call of their own. */
export type AnonaIngressUpdate = { allowPublicTraffic?: boolean; maskRequestHost?: string };
export type AnonaNetworkUpdate = SandboxNetworkUpdate | AnonaIngressUpdate;

/**
 * Throw InvalidArgumentError, before any request, for a key the update would not send, a non-boolean ingress
 * setting, or ingress settings beside egress fields (with them the whole outbound policy would be replaced too,
 * which is rarely what closing a sandbox means). Returns whether the update is Anona's ingress settings alone.
 */
export function checkNetworkUpdate(network: unknown): network is AnonaIngressUpdate {
  if (network === null || typeof network !== "object" || Array.isArray(network)) {
    throw new InvalidArgumentError("network must be an object of network settings");
  }
  const keys = Object.keys(network);
  const known = [...E2B_NETWORK_KEYS, ...ANONA_NETWORK_KEYS];
  refuseUnknown("updateNetwork", network, known);
  checkNetwork(network, known);
  const set = (k: string) => (network as Record<string, unknown>)[k] !== undefined && (network as Record<string, unknown>)[k] !== null;
  const ingress = keys.filter((k) => ANONA_NETWORK_KEYS.includes(k) && set(k)).sort();
  const egress = keys.filter((k) => E2B_NETWORK_KEYS.includes(k) && set(k)).sort();
  if (ingress.length > 0 && egress.length > 0) {
    throw new InvalidArgumentError(
      `send ${ingress.join(", ")} in its own updateNetwork call, without ${egress.join(", ")}; nothing was sent. ` +
        "Alone it leaves the outbound policy as it is; with egress fields the whole outbound policy would be replaced",
    );
  }
  const n = network as Record<string, unknown>;
  // With no known key set, e2b would send an empty update, which clears the outbound policy. That holds
  // whatever the e2b version: a key we do not list may only have got this far as a warning.
  if (keys.length > 0 && ingress.length === 0 && egress.length === 0) {
    // Sent on, this would be an empty update, which clears the outbound policy.
    throw new InvalidArgumentError("nothing is set in this update; nothing was sent. To clear the outbound policy on purpose, send an empty update {}");
  }
  if (set("allowPublicTraffic") && typeof n.allowPublicTraffic !== "boolean") throw new InvalidArgumentError("allowPublicTraffic must be true or false");
  if (set("maskRequestHost") && typeof n.maskRequestHost !== "string") throw new InvalidArgumentError("maskRequestHost must be a string, the host mask as on create");
  return ingress.length > 0;
}

/** PUT /sandboxes/{sandboxId}/network with Anona's ingress settings alone. */
export async function putIngress(config: ConnectionConfig, sandboxId: string, network: AnonaIngressUpdate, opts?: RequestOpts): Promise<void> {
  const body: Record<string, boolean | string> = {};
  if (typeof network.allowPublicTraffic === "boolean") body.allowPublicTraffic = network.allowPublicTraffic;
  if (typeof network.maskRequestHost === "string") body.maskRequestHost = network.maskRequestHost;
  await putJson(config, `/sandboxes/${encodeURIComponent(sandboxId)}/network`, body, opts);
}
