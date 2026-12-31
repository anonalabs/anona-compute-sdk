/**
 * Pause, resume, create and fork can take longer than e2b's 60 s request
 * timeout when many sandboxes are busy. These calls get five minutes unless the
 * caller set a request timeout: no more, because on Node the `fetch` e2b uses
 * gives up on a response after 300 s and e2b takes no option to change that.
 * A pause or connect whose connection is cut is then checked against the
 * sandbox's state before it is reported as failed. A pause is never sent again.
 * A connect that did take effect is sent once more, to get what only its answer
 * carries (the traffic access token); the sandbox is running, so it changes nothing else.
 */
import { ConnectionConfig } from "e2b";

import { getJson } from "./http.js";

/** Request timeout of pause, connect, create and fork when the caller set none. */
export const LIFECYCLE_TIMEOUT_MS = 300_000;

/** How the state is read after a cut call. Tests shorten it. */
export const stateCheck = {
  delaysMs: [0, 1_000, 2_000, 4_000, 8_000, 8_000],
  budgetMs: 30_000,
  requestTimeoutMs: 5_000,
  /** The longest the one extra connect may take. */
  reconnectTimeoutMs: 30_000,
};

/** What `GET /sandboxes/{id}` says, as far as this module reads it. */
export interface SandboxStateBody {
  state?: string;
  /** A pause has begun and is not finished; `state` already reads `paused`. */
  pausing?: boolean;
  envdVersion: string;
  envdAccessToken?: string;
  domain?: string;
}

/**
 * Whether `error` means the request or its answer was cut off (timeout, reset,
 * closed early), so the server may have acted. An HTTP error answer is not, and
 * nor is a connection that never opened.
 */
export function isCut(error: unknown): boolean {
  const name = (error as { name?: string } | undefined)?.name;
  if (typeof DOMException !== "undefined" && error instanceof DOMException) return name === "TimeoutError";
  if (!(error instanceof TypeError)) return false;
  if (!/fetch failed|terminated|failed to fetch|load failed|network/i.test(error.message)) return false;
  const code = (error.cause as { code?: string } | undefined)?.code;
  return !["ECONNREFUSED", "ENOTFOUND", "EAI_AGAIN", "UND_ERR_CONNECT_TIMEOUT"].includes(code ?? "");
}

/** The request timeout of the one extra connect: the caller's if it is shorter. */
export function reconnectTimeoutMs(own: number | undefined): number {
  return Math.min(own || stateCheck.reconnectTimeoutMs, stateCheck.reconnectTimeoutMs);
}

const sleep = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));

/** The sandbox once it is in `want`, or `undefined` if that is not seen in time. */
async function reached(
  config: ConnectionConfig,
  sandboxId: string,
  want: "paused" | "running",
  signal?: AbortSignal,
): Promise<SandboxStateBody | undefined> {
  const end = Date.now() + stateCheck.budgetMs;
  for (const delay of stateCheck.delaysMs) {
    if (Date.now() + delay >= end) break;
    await sleep(delay);
    if (signal?.aborted) break;
    try {
      const body = await getJson<SandboxStateBody>(config, `/sandboxes/${encodeURIComponent(sandboxId)}`, {
        requestTimeoutMs: Math.max(1, Math.min(stateCheck.requestTimeoutMs, end - Date.now())),
        signal,
      });
      if (body?.state === want && !body.pausing) return body;
    } catch {
      // The read failed too; try again.
    }
  }
  return undefined;
}

/**
 * Run `action`. If its connection is cut and the sandbox turns out to be in
 * `want`, resolve with `recovered(body)`; otherwise throw the original error.
 */
export async function orState<T>(
  action: () => Promise<T>,
  check: { config: () => ConnectionConfig; sandboxId: string; want: "paused" | "running"; signal?: AbortSignal },
  recovered: (body: SandboxStateBody) => T | Promise<T>,
): Promise<T> {
  try {
    return await action();
  } catch (error) {
    if (check.signal?.aborted || !isCut(error)) throw error;
    const body = await reached(check.config(), check.sandboxId, check.want, check.signal);
    if (!body) throw error;
    return recovered(body);
  }
}
