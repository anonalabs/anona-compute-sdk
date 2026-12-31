// The capacity wait on fork, against the fake gateway. `retries: 0` turns off
// the e2b SDK's own short retry, so every answer reaches the wait.
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { Sandbox } from "../src/index.js";
import { DEFAULT_FORK_WAIT_FOR_CAPACITY_MS, clock, resetCapacityWaitDefaults } from "../src/capacity.js";
import { API_KEY, FakeGateway } from "./fake-gateway.js";

const BUSY = { code: 503, error_code: "sandbox_busy", message: "this fork was not started" };
const RETRY = { "Should-Retry": "true", "Retry-After": "1" };
const VARS = ["E2B_API_KEY", "E2B_DOMAIN", "E2B_API_URL", "ANONA_API_KEY", "ANONA_COMPUTE_CAPACITY_WAIT"];
let saved: Record<string, string | undefined> = {};
let gw: FakeGateway;
let now = 0;
let sbx: Sandbox;
let path = "";
const real = { ...clock };

beforeEach(async () => {
  saved = Object.fromEntries(VARS.map((v) => [v, process.env[v]]));
  for (const v of VARS) delete process.env[v];
  process.env.ANONA_API_KEY = API_KEY;
  resetCapacityWaitDefaults();
  now = 0;
  clock.now = () => now;
  clock.sleep = async (ms: number) => {
    now += ms;
  };
  gw = await new FakeGateway().start();
  sbx = await Sandbox.create({ apiUrl: gw.url, retries: 0 });
  path = `/sandboxes/${sbx.sandboxId}/fork`;
});

afterEach(async () => {
  for (const v of VARS) {
    if (saved[v] === undefined) delete process.env[v];
    else process.env[v] = saved[v];
  }
  Object.assign(clock, real);
  resetCapacityWaitDefaults();
  await gw.stop();
});

const keys = () => gw.requests.filter((r) => r.path === path).map((r) => r.headers["idempotency-key"]);

describe("fork and the capacity wait", () => {
  const forms = {
    instance: (opts: object) => sbx.fork(opts),
    "by ID": (opts: object) => Sandbox.fork(sbx.sandboxId, { apiUrl: gw.url, retries: 0, ...opts }),
  };

  it.each(Object.entries(forms))("retries a retryable 503 with the same key (%s)", async (_, fork) => {
    gw.fail(path, 503, BUSY, RETRY);
    let waits = 0;
    const forks = await fork({ count: 2, onCapacityWait: () => waits++ });
    expect(forks.map((f) => f instanceof Sandbox)).toEqual([true, true]);
    expect(gw.posts(path)).toBe(2);
    expect(waits).toBe(1);
    const [first, second] = keys();
    expect(first).toMatch(/^[a-z0-9-]{36}$/);
    expect(second).toBe(first);
    const copy = forks[0] as unknown as { connectionConfig: { headers?: Record<string, string> } };
    expect(copy.connectionConfig.headers?.["Idempotency-Key"]).toBeUndefined();
    await fork({});
    expect(keys()[2]).not.toBe(first);
  });

  it.each([
    ["a 503 without Should-Retry", 503, {}],
    ["a 503 with Should-Retry: false", 503, { "Should-Retry": "false" }],
    ["a 504", 504, { "Should-Retry": "false" }],
  ])("does not retry %s", async (_, status, headers) => {
    gw.fail(path, status, { code: status, message: "no" }, headers as Record<string, string>);
    await expect(sbx.fork()).rejects.toThrow();
    expect(gw.posts(path)).toBe(1);
  });

  it("retries a 504 and a 409 marked Should-Retry with the same key", async () => {
    gw.fail(path, 504, { code: 504, message: "no answer" }, RETRY);
    gw.fail(path, 409, { code: 409, error_code: "idempotency_in_progress", message: "not finished" }, RETRY);
    const forks = await sbx.fork();
    expect(forks[0]).toBeInstanceOf(Sandbox);
    expect(keys()).toHaveLength(3);
    expect(new Set(keys()).size).toBe(1);
  });

  it("leaves a caller's key off the copies", async () => {
    const [copy] = await Sandbox.fork(sbx.sandboxId, { apiUrl: gw.url, apiHeaders: { "Idempotency-Key": "my-key" } });
    path = `/sandboxes/${(copy as Sandbox).sandboxId}/fork`;
    await (copy as Sandbox).fork();
    expect(keys()).toHaveLength(1);
    expect(keys()[0]).not.toBe("my-key");
  });

  it("returns a partly failed fork as it is", async () => {
    gw.fail(path, 201, [{ sandbox: gw.sandboxJson(sbx.sandboxId) }, { error: { code: 503, message: "no room" } }]);
    const [one, two] = await sbx.fork({ count: 2 });
    expect(one).toBeInstanceOf(Sandbox);
    expect(two).toBeInstanceOf(Error);
    expect(gw.posts(path)).toBe(1);
  });

  it("gives up at the deadline", async () => {
    gw.fail(path, 503, BUSY, RETRY, 100);
    await expect(sbx.fork({ waitForCapacityMs: 3_000 })).rejects.toThrow("not started");
    expect(now).toBe(3_000);
    expect(gw.posts(path)).toBeGreaterThanOrEqual(4);
    expect(gw.posts(path)).toBeLessThanOrEqual(5);
  });

  it("does not wait when turned off", async () => {
    gw.fail(path, 503, BUSY, RETRY);
    await expect(sbx.fork({ waitForCapacityMs: 0 })).rejects.toThrow("not started");
    expect(gw.posts(path)).toBe(1);
  });
});

describe("a fork's default wait", () => {
  const FULL = { code: 503, error_code: "sandbox_capacity_unavailable", message: "no room" };

  // A copy can only start on its source's server, so a fork waits 2 minutes by default, not a create's 10.
  it("is 2 minutes", async () => {
    gw.fail(path, 503, FULL, { "Should-Retry": "true", "Retry-After": "30" }, 100);
    await expect(sbx.fork()).rejects.toThrow();
    expect(now).toBe(DEFAULT_FORK_WAIT_FOR_CAPACITY_MS);
    expect(DEFAULT_FORK_WAIT_FOR_CAPACITY_MS).toBe(120_000);
  });

  it("can be switched off", async () => {
    gw.fail(path, 503, FULL, { "Should-Retry": "true", "Retry-After": "30" }, 100);
    await expect(sbx.fork({ waitForCapacityMs: 0 })).rejects.toThrow();
    expect(gw.posts(path)).toBe(1);
    expect(now).toBe(0);
  });
});
