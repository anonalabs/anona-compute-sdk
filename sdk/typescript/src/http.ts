import {
  AuthenticationError,
  type ConnectionConfig,
  InvalidArgumentError,
  NotFoundError,
  RateLimitError,
  SandboxError,
} from "e2b";

import { toTypedError } from "./errors.js";

/**
 * The error for a gateway error response. A plan limit or a rate limit is the
 * typed error from `./errors.ts`, which also extends the class below that the
 * same status threw before.
 */
export async function toError(res: Response): Promise<Error> {
  const text = await res.text();
  let message = text;
  let requestId = res.headers.get("x-request-id") ?? undefined;
  try {
    const body = JSON.parse(text) as { message?: string; requestId?: string };
    if (body.message) message = body.message;
    requestId ||= body.requestId;
  } catch {
    // not JSON; keep the raw text
  }
  const msg = `${res.status}: ${message}` + (requestId ? ` (request ${requestId})` : "");
  const plain = plainError(res.status, msg);
  return toTypedError(plain, {
    status: res.status,
    retryAfter: res.headers.get("retry-after"),
    requestId,
    body: text,
    message: msg,
  }) as Error;
}

function plainError(status: number, msg: string): Error {
  if (status === 400) return new InvalidArgumentError(msg);
  if (status === 401 || status === 403) return new AuthenticationError(msg);
  if (status === 404) return new NotFoundError(msg);
  if (status === 429) return new RateLimitError(msg);
  return new SandboxError(msg);
}

async function request<T>(
  config: ConnectionConfig,
  method: string,
  path: string,
  body?: unknown,
  timeoutMs?: number,
): Promise<T | undefined> {
  const headers: Record<string, string> = { ...config.headers };
  if (config.apiKey) headers["X-API-Key"] = config.apiKey;
  if (body !== undefined) headers["Content-Type"] = "application/json";
  const res = await fetch(config.apiUrl.replace(/\/+$/, "") + path, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
    signal: AbortSignal.timeout(timeoutMs || config.requestTimeoutMs || 60_000),
  });
  if (!res.ok) throw await toError(res);
  if (res.status === 204) return undefined;
  const text = await res.text();
  return text ? (JSON.parse(text) as T) : undefined;
}

/**
 * POST to `<apiUrl><path>` with the sandbox's API key and return the JSON body.
 * `timeoutMs` replaces the connection's request timeout for this call.
 */
export async function postJson<T>(
  config: ConnectionConfig,
  path: string,
  body?: unknown,
  timeoutMs?: number,
): Promise<T | undefined> {
  return request<T>(config, "POST", path, body, timeoutMs);
}

/** PUT to `<apiUrl><path>` with the sandbox's API key and return the JSON body. */
export async function putJson<T>(
  config: ConnectionConfig,
  path: string,
  body?: unknown,
): Promise<T | undefined> {
  return request<T>(config, "PUT", path, body);
}

/**
 * GET `<apiUrl><path>` with the sandbox's API key and return the JSON body.
 * `timeoutMs` replaces the connection's request timeout for this call.
 */
export async function getJson<T>(config: ConnectionConfig, path: string, timeoutMs?: number): Promise<T | undefined> {
  return request<T>(config, "GET", path, undefined, timeoutMs);
}
