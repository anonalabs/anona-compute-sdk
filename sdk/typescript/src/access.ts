/**
 * Preview links, public ports and renaming a sandbox.
 *
 * Gateway contract (Anona routes, not E2B):
 * - `POST /v1/sandboxes/{id}/preview-links` with `{port, ttlSeconds}` answers
 *   `201 {url, sandboxID, port, expiresAt}`. `ttlSeconds` is 60 to 86400 (default 3600).
 * - `POST /v1/sandboxes/{id}/preview-links:revoke-all` answers `204`. It ends
 *   every preview link and every live-view token of the sandbox.
 * - `GET /v1/sandboxes/{id}/access` answers `{sandboxID, allowPublicTraffic, publicPorts, idlePauseMinutes}`.
 * - `PUT /v1/sandboxes/{id}/ports/{port}` with `{public}` answers the same settings.
 *   Making a port public is a paid-plan feature: on Free it is refused with `403`
 *   and `error_code` `public_ports_paid_only`. At most 64 ports are public at once.
 * - `PUT /v1/sandboxes/{id}/name` with `{name}` answers `{sandboxID, name}`; `""` removes the name.
 *
 * Ports 49983 and 49800 belong to the platform and are refused with `400`.
 */
import { type ConnectionConfig, InvalidArgumentError } from "e2b";

import { requireKnown } from "./guard.js";
import { getJson, postJson, putJson, type RequestOpts } from "./http.js";

/** Default lifetime of a preview link, in seconds. */
export const DEFAULT_PREVIEW_TTL = 3600;
/** Shortest lifetime of a preview link, in seconds. */
export const MIN_PREVIEW_TTL = 60;
/** Longest lifetime of a preview link, in seconds. */
export const MAX_PREVIEW_TTL = 86400;
/** Ports that belong to the platform and can never be shared. */
export const RESERVED_PORTS: readonly number[] = [49983, 49800];

/**
 * A signed link to one port of a sandbox. Anyone with `url` can open the port
 * until `expiresAt` (RFC 3339, UTC) or until the links are revoked.
 */
export interface PreviewLink {
  url: string;
  sandboxId: string;
  port: number;
  expiresAt: string;
}

/** The wire name of `ttl`, in either spelling. */
export const TTL_ALIASES = { ttlSeconds: "did you mean ttl?", ttl_seconds: "did you mean ttl?" };

export interface PreviewLinkOpts extends RequestOpts {
  /** Lifetime in seconds, 60 to 86400. Default 3600. */
  ttl?: number;
}

/**
 * Who can reach a sandbox's ports. `allowPublicTraffic` opens every port to
 * anyone; it is set when the sandbox is created. `publicPorts` are single ports
 * made public since, sorted. `idlePauseMinutes` is the idle-pause time (`0` when off).
 */
export interface SandboxAccess {
  sandboxId: string;
  allowPublicTraffic: boolean;
  publicPorts: number[];
  idlePauseMinutes: number;
}

interface AccessResponse {
  sandboxID?: string;
  allowPublicTraffic?: boolean;
  publicPorts?: number[] | null;
  idlePauseMinutes?: number;
}

interface LinkResponse {
  url?: string;
  sandboxID?: string;
  port?: number;
  expiresAt?: string;
}

const path = (sandboxId: string) => `/v1/sandboxes/${encodeURIComponent(sandboxId)}`;

function checkPort(port: number): void {
  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    throw new InvalidArgumentError("port must be an integer from 1 to 65535");
  }
  if (RESERVED_PORTS.includes(port)) {
    throw new InvalidArgumentError(`port ${port} belongs to the platform (envd 49983, broker 49800) and cannot be shared`);
  }
}

function toAccess(body: AccessResponse | undefined, sandboxId: string): SandboxAccess {
  return {
    sandboxId: body?.sandboxID ?? sandboxId,
    allowPublicTraffic: body?.allowPublicTraffic ?? false,
    publicPorts: [...(body?.publicPorts ?? [])].sort((a, b) => a - b),
    idlePauseMinutes: body?.idlePauseMinutes ?? 0,
  };
}

/** `POST /v1/sandboxes/{sandboxId}/preview-links`. */
export async function createPreviewLink(
  config: ConnectionConfig,
  sandboxId: string,
  port: number,
  opts?: PreviewLinkOpts,
): Promise<PreviewLink> {
  requireKnown("createPreviewLink", opts, ["ttl", "signal", "requestTimeoutMs"], TTL_ALIASES);
  checkPort(port);
  const ttl = opts?.ttl ?? DEFAULT_PREVIEW_TTL;
  if (!Number.isInteger(ttl) || ttl < MIN_PREVIEW_TTL || ttl > MAX_PREVIEW_TTL) {
    throw new InvalidArgumentError(`ttl must be a whole number of seconds from ${MIN_PREVIEW_TTL} to ${MAX_PREVIEW_TTL}`);
  }
  const body = await postJson<LinkResponse>(config, `${path(sandboxId)}/preview-links`, { port, ttlSeconds: ttl }, opts);
  return {
    url: body?.url ?? "",
    sandboxId: body?.sandboxID ?? sandboxId,
    port: body?.port ?? port,
    expiresAt: body?.expiresAt ?? "",
  };
}

/** `POST /v1/sandboxes/{sandboxId}/preview-links:revoke-all`. */
export async function revokePreviewLinks(config: ConnectionConfig, sandboxId: string, opts?: RequestOpts): Promise<void> {
  await postJson(config, `${path(sandboxId)}/preview-links:revoke-all`, undefined, opts);
}

/** `GET /v1/sandboxes/{sandboxId}/access`. */
export async function getAccess(config: ConnectionConfig, sandboxId: string, opts?: RequestOpts): Promise<SandboxAccess> {
  return toAccess(await getJson<AccessResponse>(config, `${path(sandboxId)}/access`, opts), sandboxId);
}

/** `PUT /v1/sandboxes/{sandboxId}/ports/{port}`. */
export async function setPortPublic(
  config: ConnectionConfig,
  sandboxId: string,
  port: number,
  isPublic: boolean,
  opts?: RequestOpts,
): Promise<SandboxAccess> {
  checkPort(port);
  const body = await putJson<AccessResponse>(config, `${path(sandboxId)}/ports/${port}`, { public: isPublic }, opts);
  return toAccess(body, sandboxId);
}

/** `PUT /v1/sandboxes/{sandboxId}/name`. Resolves to the name stored (`""` for none). */
export async function rename(config: ConnectionConfig, sandboxId: string, name: string, opts?: RequestOpts): Promise<string> {
  if (typeof name !== "string") throw new InvalidArgumentError('name must be a string; "" removes the name');
  const body = await putJson<{ sandboxID?: string; name?: string }>(config, `${path(sandboxId)}/name`, { name }, opts);
  return body?.name ?? "";
}
