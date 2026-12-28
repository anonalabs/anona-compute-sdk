/**
 * Help requests: an agent asks for a person, and waits. On for every team. A deployment can still turn it
 * off for a team; there every route answers `404` and these calls throw `NotFoundError`.
 *
 * Gateway contract (Anona routes, not E2B):
 * - From outside the sandbox, with your API key: `POST /v1/sandboxes/{id}/help-requests`,
 *   `GET .../{request}` (`?wait=N` long-polls, at most 50 s) and `POST .../{request}/done`.
 * - From inside the sandbox, with the sandbox's own token (`ANONA_HELP_TOKEN` at `ANONA_HELP_URL`, set by the
 *   platform at create): `POST /v1/sandbox-help/requests` and `GET /v1/sandbox-help/requests/{request}`. The
 *   token can only raise and read requests for its own sandbox and carries no API key.
 *
 * The team is told by webhook (`sandbox.help_requested`) or, with no webhook, by email; a person opens the
 * live view, does the step and marks the request done. `askForHelp` waits for that.
 */
import { type ConnectionConfig, InvalidArgumentError, NotFoundError } from "e2b";
import { readFileSync } from "node:fs";

import { requireKnown } from "./guard.js";
import { getJson, postJson, type RequestOpts, toError } from "./http.js";

/** Longest single long-poll the gateway honours is 50 s; use less. */
export const POLL_SECONDS = 45;
/** Slack on top of a long-poll's hold time before the client gives up on the response. */
export const POLL_TIMEOUT_MARGIN_SECONDS = 20;
/** Default time to wait for a person, and the longest a request may be given. */
export const DEFAULT_TIMEOUT_SECONDS = 900;
export const MAX_TIMEOUT_SECONDS = 14400;
/** Longest `reason` and `message` the gateway accepts, in characters after trimming. */
export const MAX_REASON = 120;
export const MAX_MESSAGE = 2000;

export type HelpStatus = "open" | "done" | "timed_out";

export interface HelpRequest {
  id: string;
  sandboxId: string;
  reason: string;
  message: string;
  status: HelpStatus;
  expiresAt: string;
  resolvedAt?: string | null;
  resolvedBy?: string;
  createdAt?: string;
  sandboxName?: string;
  /**
   * Opens the sandbox's live view with control, so whoever holds it can drive the sandbox: treat it as a
   * secret. Only the answer to a create has it. It is not enumerable, so it stays out of `console.log`,
   * `JSON.stringify` and spreads; read it by name.
   */
  readonly liveViewUrl?: string;
}

function toHelpRequest(raw: unknown): HelpRequest {
  const { liveViewUrl, ...rest } = (raw ?? {}) as HelpRequest;
  if (typeof liveViewUrl === "string" && liveViewUrl) {
    Object.defineProperty(rest, "liveViewUrl", { value: liveViewUrl, enumerable: false });
  }
  return rest;
}

export interface AskForHelpOpts {
  /** What you need, short: "login needed", at most 120 characters. Never a password or code. */
  reason: string;
  /** What you were doing and what the person must do, at most 2000 characters. No secrets. */
  message?: string;
  /** Wait for a person to mark it done (default true); false returns the open request. */
  wait?: boolean;
  /** Seconds to wait, 30 to 14400 (default 900). */
  timeoutSeconds?: number;
  /** Cancels the calls, the wait included. */
  signal?: AbortSignal;
  /** Test hooks. */
  now?: () => number;
}

// chars counts code points, as the gateway does, not UTF-16 units.
function chars(s: string): number {
  return [...s].length;
}

const ASK_KEYS = ["reason", "message", "wait", "timeoutSeconds", "signal", "now"];
const ALIASES = { timeout: "did you mean timeoutSeconds?", timeout_seconds: "did you mean timeoutSeconds?" };

function check(o: AskForHelpOpts, also: readonly string[] = []): number {
  requireKnown("askForHelp", o, [...ASK_KEYS, ...also], ALIASES);
  const t = o.timeoutSeconds ?? DEFAULT_TIMEOUT_SECONDS;
  if (typeof o.reason !== "string" || !o.reason.trim() || chars(o.reason.trim()) > MAX_REASON) {
    throw new InvalidArgumentError(`reason is required: short text of at most ${MAX_REASON} characters`);
  }
  if (o.message !== undefined && (typeof o.message !== "string" || chars(o.message.trim()) > MAX_MESSAGE)) {
    throw new InvalidArgumentError(`message must be text of at most ${MAX_MESSAGE} characters`);
  }
  if (!Number.isFinite(t) || t < 30 || t > MAX_TIMEOUT_SECONDS) {
    throw new InvalidArgumentError(`timeoutSeconds must be 30 to ${MAX_TIMEOUT_SECONDS}`);
  }
  return Math.floor(t);
}

function body(o: AskForHelpOpts, t: number): Record<string, unknown> {
  const b: Record<string, unknown> = { reason: o.reason.trim(), timeoutSeconds: t };
  if (o.message) b.message = o.message;
  return b;
}

async function waitFor(
  get: (id: string, waitSeconds: number) => Promise<HelpRequest>,
  first: HelpRequest,
  timeout: number,
  now: () => number,
): Promise<HelpRequest> {
  const started = now();
  let cur = first;
  while (cur.status === "open") {
    const left = timeout - (now() - started) / 1000;
    if (left <= 0) break;
    cur = await get(cur.id, Math.max(1, Math.min(POLL_SECONDS, Math.floor(left))));
  }
  return cur;
}

/** `sandbox.help`: ask a person for help from outside the sandbox, with your API key. */
/**
 * Per-request timeout for a long-poll: the hold plus a margin, never below the client's own timeout.
 * Undefined (the client default) when there is no hold.
 */
export function pollTimeoutMs(config: ConnectionConfig, waitSeconds: number): number | undefined {
  if (!waitSeconds) return undefined;
  const hold = (Math.floor(waitSeconds) + POLL_TIMEOUT_MARGIN_SECONDS) * 1000;
  return Math.max(hold, config.requestTimeoutMs || 0);
}

export class Help {
  constructor(
    private readonly sandboxId: string,
    private readonly config: ConnectionConfig,
  ) {}

  private get path(): string {
    return `/v1/sandboxes/${encodeURIComponent(this.sandboxId)}/help-requests`;
  }

  /** Raise a request and return at once. */
  async request(opts: AskForHelpOpts): Promise<HelpRequest> {
    const t = check(opts);
    return toHelpRequest(await postJson<HelpRequest>(this.config, this.path, body(opts, t), { signal: opts.signal }));
  }

  /** Read a request; `waitSeconds` (at most 50) long-polls while it is open. */
  async get(requestId: string, waitSeconds = 0, opts?: RequestOpts): Promise<HelpRequest> {
    const q = waitSeconds ? `?wait=${Math.floor(waitSeconds)}` : "";
    return toHelpRequest(
      await getJson<HelpRequest>(this.config, `${this.path}/${encodeURIComponent(requestId)}${q}`, {
        signal: opts?.signal,
        requestTimeoutMs: pollTimeoutMs(this.config, waitSeconds) ?? opts?.requestTimeoutMs,
      }),
    );
  }

  /** Mark a request done, which releases the agent waiting on it. Needs a key allowed to manage integrations. */
  async done(requestId: string, opts?: RequestOpts): Promise<HelpRequest> {
    return toHelpRequest(await postJson<HelpRequest>(this.config, `${this.path}/${encodeURIComponent(requestId)}/done`, {}, opts));
  }

  /** Raise a request and, unless `wait` is false, wait until a person marks it done or `timeoutSeconds` pass. */
  async ask(opts: AskForHelpOpts): Promise<HelpRequest> {
    const t = check(opts);
    const first = await this.request(opts);
    if (opts.wait === false) return first;
    return waitFor((id, w) => this.get(id, w, { signal: opts.signal }), first, t, opts.now ?? Date.now);
  }
}

function readKv(path: string): Record<string, string> {
  const out: Record<string, string> = {};
  try {
    for (const line of readFileSync(path, "utf8").split("\n")) {
      const i = line.indexOf("=");
      if (i > 0) out[line.slice(0, i)] = line.slice(i + 1);
    }
  } catch {
    // no file: the feature is off for this sandbox
  }
  return out;
}

export interface SandboxHelpCredentials {
  url: string;
  token: string;
  /** Empty when the guest does not know it; the token names the sandbox itself. */
  sandboxId: string;
}

/** Credentials from inside a sandbox that may ask for help, or undefined. */
export function sandboxCredentials(
  env: Record<string, string | undefined> = typeof process === "undefined" ? {} : process.env,
  files: { help: string; sandboxId: string } = { help: "/run/anona/help.env", sandboxId: "/run/anona/sandbox-id" },
): SandboxHelpCredentials | undefined {
  let url = env.ANONA_HELP_URL ?? "";
  let token = env.ANONA_HELP_TOKEN ?? "";
  if (!url || !token) {
    const f = readKv(files.help);
    url ||= f.ANONA_HELP_URL ?? "";
    token ||= f.ANONA_HELP_TOKEN ?? "";
  }
  let sandboxId = env.ANONA_SANDBOX_ID ?? "";
  if (!sandboxId) {
    try {
      sandboxId = readFileSync(files.sandboxId, "utf8").trim();
    } catch {
      // not in a sandbox
    }
  }
  if (!url || !token) return undefined;
  return { url: url.replace(/\/+$/, ""), token, sandboxId };
}

export interface InsideOpts {
  env?: Record<string, string | undefined>;
  files?: { help: string; sandboxId: string };
  fetch?: typeof fetch;
}

/**
 * From inside a sandbox: ask a person for help and wait until they mark it done.
 *
 * Uses `ANONA_HELP_TOKEN` and `ANONA_HELP_URL`, which the platform puts in the sandbox when help requests are
 * on for your team; no API key is needed or used. Throws `NotFoundError` when they are not there. Never put a
 * password or code in `reason` or `message`: the person types it themselves in the live view.
 */
export async function askForHelp(opts: AskForHelpOpts & InsideOpts): Promise<HelpRequest> {
  const creds = sandboxCredentials(opts.env, opts.files);
  if (!creds) throw new NotFoundError("help requests are not enabled for this sandbox");
  const t = check(opts, ["env", "files", "fetch"]);
  const f = opts.fetch ?? fetch;
  const call = async (method: string, path: string, payload?: unknown): Promise<HelpRequest> => {
    const res = await f(creds.url + path, {
      method,
      headers: {
        "X-Anona-Help-Token": creds.token,
        Accept: "application/json",
        ...(creds.sandboxId ? { "X-Anona-Sandbox": creds.sandboxId } : {}),
        ...(payload === undefined ? {} : { "Content-Type": "application/json" }),
      },
      body: payload === undefined ? undefined : JSON.stringify(payload),
      signal: opts.signal
        ? AbortSignal.any([opts.signal, AbortSignal.timeout((POLL_SECONDS + 20) * 1000)])
        : AbortSignal.timeout((POLL_SECONDS + 20) * 1000),
    });
    if (!res.ok) throw await toError(res);
    return toHelpRequest(await res.json());
  };
  const first = await call("POST", "/v1/sandbox-help/requests", body(opts, t));
  if (opts.wait === false) return first;
  return waitFor(
    (id, w) => call("GET", `/v1/sandbox-help/requests/${encodeURIComponent(id)}?wait=${w}`),
    first,
    t,
    opts.now ?? Date.now,
  );
}
