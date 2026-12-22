// Plan limits and rate limits come back as typed errors, against the fake gateway.
// The bodies and headers are what the gateway writes: e2b.WritePlanLimit
// (Should-Retry: false, no Retry-After) and the middleware's planRate
// (Retry-After, Should-Retry: false).
import { AuthenticationError, RateLimitError, SandboxError } from "e2b";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import {
  type AnonaSandboxOpts,
  PlanLimitAuthenticationError,
  PlanLimitError,
  PlanLimitRateLimitError,
  PlanLimitSandboxError,
  RateLimitedError,
  Sandbox,
} from "../src/index.js";
import { CAPACITY_WAIT_ENV, resetCapacityWaitDefaults } from "../src/capacity.js";
import { parseRetryAfter, toTypedError } from "../src/errors.js";
import { API_KEY, FakeGateway } from "./fake-gateway.js";

const CREATE = "/v2/sandboxes";
const NO_RETRY = { "Should-Retry": "false", "X-Request-Id": "req-123" };

const planLimit = (status: number, name: string, limit: number, current: number, message: string) => ({
  code: status,
  message,
  error_code: "plan_limit_exceeded",
  limit_name: name,
  limit,
  current,
  plan: "free",
  requestId: "req-123",
});
const TEMPLATES = planLimit(403, "templates", 3, 3, "the Free plan allows 3 templates; delete one or upgrade");
const CONCURRENT = planLimit(429, "concurrent_sandboxes", 5, 5, "the Free plan allows 5 sandboxes at once; stop one or upgrade");
const RATE = {
  code: 429,
  message:
    "sandbox create rate limit reached: the Free plan allows 10 sandbox creates a minute " +
    "(creates_per_minute); retry in 7s, or upgrade the plan",
  error_code: "rate_limited",
  limit_name: "creates_per_minute",
  limit: 10,
  plan: "free",
  requestId: "req-456",
};

const VARS = ["E2B_API_KEY", "E2B_DOMAIN", "E2B_API_URL", "ANONA_API_KEY", CAPACITY_WAIT_ENV];
let saved: Record<string, string | undefined> = {};
let gw: FakeGateway;

beforeEach(async () => {
  saved = Object.fromEntries(VARS.map((v) => [v, process.env[v]]));
  for (const v of VARS) delete process.env[v];
  process.env.ANONA_API_KEY = API_KEY;
  resetCapacityWaitDefaults();
  gw = await new FakeGateway().start();
});

afterEach(async () => {
  for (const v of VARS) {
    if (saved[v] === undefined) delete process.env[v];
    else process.env[v] = saved[v];
  }
  resetCapacityWaitDefaults();
  await gw.stop();
});

// retries 0: e2b's own retry is not under test; waitForCapacityMs 0: neither is the capacity wait.
const create = (opts: AnonaSandboxOpts = {}) =>
  Sandbox.create({ apiUrl: gw.url, retries: 0, waitForCapacityMs: 0, ...opts });

async function caught(p: Promise<unknown>): Promise<unknown> {
  try {
    await p;
  } catch (error) {
    return error;
  }
  throw new Error("expected a rejection");
}

function expectPlanLimit(err: unknown, status: number, name: string, limit: number, current: number) {
  expect(err).toBeInstanceOf(PlanLimitError);
  expect(err).not.toBeInstanceOf(RateLimitedError);
  if (!(err instanceof PlanLimitError)) throw err;
  expect(err.errorCode).toBe("plan_limit_exceeded");
  expect(err.limitName).toBe(name);
  expect([err.limit, err.current, err.plan]).toEqual([limit, current, "free"]);
  expect(err.status).toBe(status);
  expect(err.requestId).toBe("req-123");
  expect(err.retryAfter).toBeUndefined();
  expect(err.message.startsWith(`${status}: `)).toBe(true);
  expect(err.message).toContain("(request req-123)");
}

describe("plan limits", () => {
  it("a 403 plan limit on create is a PlanLimitError and still a SandboxError", async () => {
    gw.fail(CREATE, 403, TEMPLATES, NO_RETRY);
    const err = await caught(create());
    expectPlanLimit(err, 403, "templates", 3, 3);
    expect(err).toBeInstanceOf(SandboxError); // what e2b threw for a 403 before
    expect(err).toBeInstanceOf(PlanLimitSandboxError);
    expect((err as SandboxError).statusCode).toBe(403);
    expect((err as Error).message).toContain("delete one or upgrade");
    expect(gw.posts(CREATE)).toBe(1);
  });

  it("a 403 plan limit on an Anona endpoint is a PlanLimitError and still an AuthenticationError", async () => {
    const sbx = await create();
    gw.fail(`/v1/sandboxes/${sbx.sandboxId}/viewer-tokens`, 403, TEMPLATES, NO_RETRY);
    const err = await caught(sbx.live.token());
    expectPlanLimit(err, 403, "templates", 3, 3);
    expect(err).toBeInstanceOf(AuthenticationError); // what toError threw for a 403 before
    expect(err).toBeInstanceOf(PlanLimitAuthenticationError);
    expect((err as Error).message).toBe(`403: ${TEMPLATES.message} (request req-123)`);
  });

  it("a 429 plan limit on create is a PlanLimitError and still a RateLimitError", async () => {
    gw.fail(CREATE, 429, CONCURRENT, NO_RETRY, 5);
    const err = await caught(create());
    expectPlanLimit(err, 429, "concurrent_sandboxes", 5, 5);
    expect(err).toBeInstanceOf(RateLimitError); // old handlers still catch it
    expect(err).toBeInstanceOf(PlanLimitRateLimitError);
    expect((err as RateLimitError).statusCode).toBe(429);
    expect((err as Error).message).not.toContain("try again later"); // e2b's wording; waiting will not fix this
    expect(gw.posts(CREATE)).toBe(1);
  });

  it("a 429 plan limit is thrown at once with the capacity wait on", async () => {
    gw.fail(CREATE, 429, CONCURRENT, NO_RETRY, 5);
    const err = await caught(create({ waitForCapacityMs: 600_000 }));
    expect(err).toBeInstanceOf(PlanLimitError);
    expect(gw.posts(CREATE)).toBe(1);
  });

  it("other error codes are not plan limits", async () => {
    for (const [status, code] of [
      [402, "credit_exhausted"],
      [403, "sandbox_quota_exceeded"],
      [403, "public_ports_paid_only"],
    ] as const) {
      gw.fail(CREATE, status, { code: status, message: "no", error_code: code }, NO_RETRY);
      const err = await caught(create());
      expect(err).not.toBeInstanceOf(PlanLimitError);
      expect((err as Error).constructor).toBe(SandboxError);
    }
  });
});

describe("rate limits", () => {
  it("a 429 rate_limited on create is a RateLimitedError with retryAfter, not a PlanLimitError", async () => {
    gw.fail(CREATE, 429, RATE, { "Should-Retry": "false", "Retry-After": "7" });
    const err = await caught(create());
    expect(err).toBeInstanceOf(RateLimitedError);
    expect(err).toBeInstanceOf(RateLimitError);
    expect(err).not.toBeInstanceOf(PlanLimitError);
    const e = err as RateLimitedError;
    expect(e.retryAfter).toBe(7);
    expect(e.errorCode).toBe("rate_limited");
    expect(e.limitName).toBe("creates_per_minute");
    expect([e.limit, e.current, e.plan]).toEqual([10, undefined, "free"]);
    expect([e.status, e.statusCode]).toEqual([429, 429]);
    expect(e.requestId).toBe("req-456");
    expect(e.message).toContain("retry in 7s");
    expect(e.message).toContain("(request req-456)");
  });

  it("a 429 rate_limited on an Anona endpoint is a RateLimitedError", async () => {
    const sbx = await create();
    gw.fail(`/v1/sandboxes/${sbx.sandboxId}/viewer-tokens`, 429, RATE, { "Retry-After": "7", "X-Request-Id": "req-456" });
    const err = await caught(sbx.live.token());
    expect(err).toBeInstanceOf(RateLimitedError);
    expect(err).not.toBeInstanceOf(PlanLimitError);
    expect((err as RateLimitedError).retryAfter).toBe(7);
    expect((err as Error).message).toBe(`429: ${RATE.message} (request req-456)`);
  });
});

describe("unrelated errors", () => {
  it("a 403 without an error_code on an Anona endpoint is a plain AuthenticationError", async () => {
    const sbx = await create();
    gw.fail(`/v1/sandboxes/${sbx.sandboxId}/viewer-tokens`, 403, { code: 403, message: "API key is not allowed here" });
    const err = await caught(sbx.live.token());
    expect((err as Error).constructor).toBe(AuthenticationError);
    expect(err).not.toBeInstanceOf(PlanLimitError);
  });

  it("a 403 without an error_code on create is a plain SandboxError", async () => {
    gw.fail(CREATE, 403, { code: 403, message: "team is disabled" });
    const err = await caught(create());
    expect((err as Error).constructor).toBe(SandboxError);
  });

  it("a bad key is a plain AuthenticationError", async () => {
    process.env.ANONA_API_KEY = "e2b_" + "f".repeat(40);
    const err = await caught(create());
    expect((err as Error).constructor).toBe(AuthenticationError);
  });
});

describe("toTypedError without the body", () => {
  it("a 429 with Retry-After is a rate limit; without it, it is left alone", () => {
    const withHeader = toTypedError(new RateLimitError("x"), { status: 429, retryAfter: "3" });
    expect(withHeader).toBeInstanceOf(RateLimitedError);
    expect((withHeader as RateLimitedError).retryAfter).toBe(3);
    const bare = new RateLimitError("x");
    expect(toTypedError(bare, { status: 429 })).toBe(bare);
  });
});

it("parseRetryAfter reads seconds and HTTP dates", () => {
  expect(parseRetryAfter("7")).toBe(7);
  expect(parseRetryAfter("1.5")).toBe(1.5);
  expect(parseRetryAfter("-3")).toBe(0);
  expect(parseRetryAfter(undefined)).toBeUndefined();
  expect(parseRetryAfter("")).toBeUndefined();
  expect(parseRetryAfter("soon")).toBeUndefined();
  const now = Date.parse("2026-12-22T10:00:00Z");
  expect(parseRetryAfter("Tue, 22 Dec 2026 10:00:30 GMT", now)).toBe(30);
});
