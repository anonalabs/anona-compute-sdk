/**
 * Typed errors for plan limits and rate limits.
 *
 * The API refuses a request in two ways that both can answer `429`, and they
 * need opposite handling:
 *
 * - `PlanLimitError`: the team is at one of its plan's limits (`errorCode`
 *   `plan_limit_exceeded`). Waiting does not clear it; stopping or deleting
 *   something, or upgrading the plan, does. `retryAfter` is always
 *   `undefined`. It is `429` for a limit on what runs at once
 *   (`concurrent_sandboxes`, `concurrent_vcpu`, `concurrent_at_max_size`) and
 *   `403` for every other limit (`templates`, `api_keys`, ...).
 * - `RateLimitedError`: too many requests in a short time (`errorCode`
 *   `rate_limited`). Retry after `retryAfter` seconds.
 *
 * Each concrete class extends the e2b error the same response threw before,
 * so `instanceof RateLimitError` (and `SandboxError` / `AuthenticationError`
 * for a `403`) keeps working. `PlanLimitError` is matched with `instanceof`
 * through a brand, as no single class can extend all three.
 */
import { AuthenticationError, RateLimitError, SandboxError } from "e2b";

export const PLAN_LIMIT_EXCEEDED = "plan_limit_exceeded";
export const RATE_LIMITED = "rate_limited";

/** Fields of `PlanLimitError` and `RateLimitedError`. */
export interface LimitErrorDetails {
  /** The API's `error_code`: `plan_limit_exceeded` or `rate_limited`. */
  errorCode?: string;
  /** Which limit (`limit_name`), e.g. `concurrent_sandboxes`, `templates` or `creates_per_minute`. */
  limitName?: string;
  /** The plan's value for the limit, in the limit's own unit. */
  limit?: number;
  /** What is in use now (plan limits only). */
  current?: number;
  /** The team's plan id, e.g. `free`. */
  plan?: string;
  /** HTTP status of the refusal. */
  status: number;
  /** The request id, for a support ticket. */
  requestId?: string;
  /** Seconds to wait before retrying (`Retry-After`); `undefined` for a plan limit. */
  retryAfter?: number;
  /** The API's own message, without the status or request id. */
  apiMessage: string;
}

const BRAND: unique symbol = Symbol.for("@anona-labs/compute-sdk/PlanLimitError");

function brand(err: object, details: LimitErrorDetails): void {
  Object.assign(err, details);
  Object.defineProperty(err, BRAND, { value: true });
}

/**
 * A refusal at a plan limit. Retrying as is will not succeed: free up what
 * `limitName` names or upgrade `plan`. Use it with `instanceof`; the error
 * thrown is one of `PlanLimitRateLimitError`, `PlanLimitSandboxError` and
 * `PlanLimitAuthenticationError`.
 */
export abstract class PlanLimitError extends Error {
  static [Symbol.hasInstance](value: unknown): value is PlanLimitError & LimitErrorDetails {
    return typeof value === "object" && value !== null && (value as { [BRAND]?: boolean })[BRAND] === true;
  }
}
export interface PlanLimitError extends LimitErrorDetails {}

/** A `429` plan limit (what runs at once). Also a `RateLimitError`. */
export class PlanLimitRateLimitError extends RateLimitError {
  constructor(message: string, details: LimitErrorDetails) {
    super(message);
    this.name = "PlanLimitRateLimitError";
    brand(this, details);
  }
}
export interface PlanLimitRateLimitError extends LimitErrorDetails {}

/** A `403` plan limit from a sandbox call such as `Sandbox.create`. Also a `SandboxError`, which e2b throws for a `403`. */
export class PlanLimitSandboxError extends SandboxError {
  constructor(message: string, details: LimitErrorDetails) {
    super(message);
    this.name = "PlanLimitSandboxError";
    brand(this, details);
    this.statusCode = details.status;
  }
}
export interface PlanLimitSandboxError extends LimitErrorDetails {}

/** A `403` plan limit from an Anona endpoint (live view, SSH, help, ...). Also an `AuthenticationError`, which those calls throw for a `403`. */
export class PlanLimitAuthenticationError extends AuthenticationError {
  constructor(message: string, details: LimitErrorDetails) {
    super(message);
    this.name = "PlanLimitAuthenticationError";
    brand(this, details);
  }
}
export interface PlanLimitAuthenticationError extends LimitErrorDetails {}

/** A `429` rate limit: retry after `retryAfter` seconds. Also a `RateLimitError`; never a `PlanLimitError`. */
export class RateLimitedError extends RateLimitError {
  constructor(message: string, details: LimitErrorDetails) {
    super(message);
    this.name = "RateLimitedError";
    Object.assign(this, details);
  }
}
export interface RateLimitedError extends LimitErrorDetails {}

/** Seconds in a `Retry-After` header: a number of seconds or an HTTP date; `undefined` when missing or unreadable. */
export function parseRetryAfter(value: string | null | undefined, now: number = Date.now()): number | undefined {
  const v = (value ?? "").trim();
  if (!v) return undefined;
  if (/^-?\d+(\.\d+)?$/.test(v)) return Math.max(Number(v), 0);
  const when = Date.parse(v);
  return Number.isNaN(when) ? undefined : Math.max((when - now) / 1000, 0);
}

/** What one error response said. */
export interface ErrorResponse {
  status?: number;
  retryAfter?: string | null;
  requestId?: string | null;
  /** The response body, when it could be read. */
  body?: string;
  /** The replacement's message; by default built from the response. */
  message?: string;
}

const str = (v: unknown): string | undefined => (typeof v === "string" && v ? v : undefined);
const int = (v: unknown): number | undefined => (typeof v === "number" && Number.isInteger(v) ? v : undefined);

/**
 * The typed error for a response that threw `error`, or `error` itself. Only
 * an error whose class is exactly e2b's `RateLimitError`, `SandboxError` or
 * `AuthenticationError` is replaced, by a subclass of the same class.
 */
export function toTypedError(error: unknown, res: ErrorResponse): unknown {
  const status = res.status;
  if (!status || !(error instanceof Error)) return error;
  let body: Record<string, unknown> = {};
  if (res.body !== undefined) {
    try {
      const parsed: unknown = JSON.parse(res.body);
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) body = parsed as Record<string, unknown>;
    } catch {
      // not JSON
    }
  }
  const code = str(body.error_code);
  const requestId = res.requestId || str(body.requestId);
  const apiMessage = str(body.message) ?? "";
  const suffix = requestId ? ` (request ${requestId})` : "";
  const details: LimitErrorDetails = {
    errorCode: code,
    limitName: str(body.limit_name),
    limit: int(body.limit),
    current: undefined,
    plan: str(body.plan),
    status,
    requestId,
    retryAfter: undefined,
    apiMessage,
  };
  const ctor = error.constructor;
  if (code === PLAN_LIMIT_EXCEEDED) {
    details.current = int(body.current);
    const message = res.message ?? `${status}: ${apiMessage || "plan limit reached"}${suffix}`;
    if (ctor === RateLimitError) return new PlanLimitRateLimitError(message, details);
    if (ctor === SandboxError) return new PlanLimitSandboxError(message, details);
    if (ctor === AuthenticationError) return new PlanLimitAuthenticationError(message, details);
    return error;
  }
  // Without the body a 429 is a rate limit only if it says when to retry:
  // a plan limit never sends Retry-After.
  const retryAfter = parseRetryAfter(res.retryAfter);
  if (status === 429 && ctor === RateLimitError && (res.body !== undefined || retryAfter !== undefined)) {
    details.retryAfter = retryAfter;
    return new RateLimitedError(res.message ?? `${error.message}${suffix}`, details);
  }
  return error;
}
