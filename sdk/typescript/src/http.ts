import {
  ApiClient,
  AuthenticationError,
  type ConnectionConfig,
  type ConnectionOpts,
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

/** The per-call options of e2b's methods that an Anona call honours. */
export type RequestOpts = Pick<ConnectionOpts, "signal" | "requestTimeoutMs">;

/**
 * `fetch` through the connection's `proxy`, as e2b's own calls use it: e2b's API client, which makes the
 * proxying transport. Retries are off, as for a direct call.
 */
async function viaProxy(config: ConnectionConfig, method: string, path: string, init: { body?: unknown; signal: AbortSignal }): Promise<Response> {
  const client = new ApiClient({ ...config, retries: 0 } as ConnectionConfig, { requireApiKey: false });
  let answer: Response | undefined;
  client.api.use({
    onResponse: ({ response }: { response: Response }) => {
      answer = response.clone();
      return undefined;
    },
  });
  const send = (client.api as unknown as Record<string, (path: string, init: object) => Promise<unknown>>)[method]!;
  await send(path, { ...init, parseAs: "stream" });
  return answer!;
}

async function request<T>(
  config: ConnectionConfig,
  method: string,
  path: string,
  body?: unknown,
  opts?: RequestOpts,
): Promise<T | undefined> {
  const timeout = AbortSignal.timeout(opts?.requestTimeoutMs || config.requestTimeoutMs || 60_000);
  const signal = opts?.signal ? AbortSignal.any([opts.signal, timeout]) : timeout;
  signal.throwIfAborted();
  let res: Response;
  if (config.proxy) {
    res = await viaProxy(config, method, path, { body, signal });
  } else {
    const headers: Record<string, string> = { ...config.headers };
    if (config.apiKey) headers["X-API-Key"] = config.apiKey;
    if (body !== undefined) headers["Content-Type"] = "application/json";
    res = await fetch(config.apiUrl.replace(/\/+$/, "") + path, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
      signal,
    });
  }
  if (!res.ok) throw await toError(res);
  if (res.status === 204) return undefined;
  const text = await res.text();
  return text ? (JSON.parse(text) as T) : undefined;
}

/** POST to `<apiUrl><path>` with the sandbox's API key and return the JSON body. */
export async function postJson<T>(config: ConnectionConfig, path: string, body?: unknown, opts?: RequestOpts): Promise<T | undefined> {
  return request<T>(config, "POST", path, body, opts);
}

/** PUT to `<apiUrl><path>` with the sandbox's API key and return the JSON body. */
export async function putJson<T>(config: ConnectionConfig, path: string, body?: unknown, opts?: RequestOpts): Promise<T | undefined> {
  return request<T>(config, "PUT", path, body, opts);
}

/** GET `<apiUrl><path>` with the sandbox's API key and return the JSON body. */
export async function getJson<T>(config: ConnectionConfig, path: string, opts?: RequestOpts): Promise<T | undefined> {
  return request<T>(config, "GET", path, undefined, opts);
}
