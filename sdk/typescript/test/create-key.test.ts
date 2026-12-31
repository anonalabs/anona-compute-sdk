// The Idempotency-Key on create, against the fake gateway: a retry can never make a second sandbox.
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { Sandbox } from "../src/index.js";
import { clock, resetCapacityWaitDefaults, withKey } from "../src/capacity.js";
import { API_KEY, FakeGateway } from "./fake-gateway.js";

const VARS = ["E2B_API_KEY", "E2B_DOMAIN", "E2B_API_URL", "ANONA_API_KEY", "ANONA_COMPUTE_CAPACITY_WAIT"];
let saved: Record<string, string | undefined> = {};
let gw: FakeGateway;
const real = { ...clock };

beforeEach(async () => {
  saved = Object.fromEntries(VARS.map((v) => [v, process.env[v]]));
  for (const v of VARS) delete process.env[v];
  process.env.ANONA_API_KEY = API_KEY;
  resetCapacityWaitDefaults();
  clock.sleep = async () => {};
  gw = await new FakeGateway().start();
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

const keys = () => gw.requests.filter((r) => r.path === "/v2/sandboxes").map((r) => r.headers["idempotency-key"]);

describe("the Idempotency-Key on create", () => {
  // retries: 0 leaves the retry to the capacity wait; the default is e2b's own retry.
  it.each([
    ["the capacity wait", { retries: 0 }],
    ["e2b's own retry", {}],
  ])("gets the recorded sandbox when the first answer is lost (%s)", async (_, extra) => {
    gw.lose = [503];
    const sbx = await Sandbox.create({ apiUrl: gw.url, ...extra });
    const [first, second] = keys();
    expect(keys()).toHaveLength(2);
    expect(first).toMatch(/^[a-z0-9-]{36}$/);
    expect(second).toBe(first);
    expect(gw.sandboxes.size).toBe(1);
    expect(sbx.sandboxId).toBe(gw.keys.get(first as string));
  });

  it("retries a 504 and then a 409 in progress until the key settles", async () => {
    gw.lose = [504, 409];
    const sbx = await Sandbox.create({ apiUrl: gw.url, retries: 0 });
    expect(keys()).toHaveLength(3);
    expect(new Set(keys()).size).toBe(1);
    expect(gw.sandboxes.size).toBe(1);
    expect(sbx.sandboxId).toBe(gw.keys.get(keys()[0] as string));
  });

  it("raises the last error when the wait runs out", async () => {
    let now = 0;
    clock.now = () => now;
    clock.sleep = async (ms: number) => {
      now += ms;
    };
    gw.lose = [504, ...Array<409>(20).fill(409)];
    const error = await Sandbox.create({ apiUrl: gw.url, retries: 0, waitForCapacityMs: 3_000 }).catch((e) => e);
    expect(error.message).toContain("lost 409");
    expect(error.idempotencyKey).toBe(keys()[0]);
    expect(error.message).toContain(keys()[0]);
    expect(now).toBe(3_000);
    expect(new Set(keys()).size).toBe(1);
    expect(gw.sandboxes.size).toBe(1);
  });

  it.each(["headers", "apiHeaders"])("a caller's key in %s does not stay on the sandbox", async (name) => {
    const mine = { apiUrl: gw.url, [name]: { "Idempotency-Key": "my-key" } };
    const made = await Sandbox.create(mine);
    const connected = await Sandbox.connect(made.sandboxId, mine);
    const path = `/sandboxes/${made.sandboxId}/fork`;
    await made.fork();
    await connected.fork();
    const sent = gw.requests.filter((r) => r.path === path).map((r) => r.headers["idempotency-key"]);
    expect(sent).toHaveLength(2);
    expect(sent).not.toContain("my-key");
    expect(sent[1]).not.toBe(sent[0]);
  });

  it.each([504, 409])("connect, which has no key, does not retry a %s", async (status) => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    const path = `/v2/sandboxes/${sbx.sandboxId}/connect`;
    gw.fail(path, status, { code: status, message: "no" }, { "Should-Retry": "true", "Retry-After": "0" });
    await expect(Sandbox.connect(sbx.sandboxId, { apiUrl: gw.url, retries: 0 })).rejects.toThrow();
    expect(gw.posts(path)).toBe(1);
  });

  it("is new for each create call", async () => {
    await Sandbox.create({ apiUrl: gw.url });
    await Sandbox.create({ apiUrl: gw.url });
    const [first, second] = keys();
    expect(first).toBeTruthy();
    expect(second).not.toBe(first);
    expect(gw.sandboxes.size).toBe(2);
  });

  it.each([
    ["idempotencyKey", { idempotencyKey: "my-key" }],
    ["a headers entry", { headers: { "idempotency-key": "my-key" } }],
    ["an apiHeaders entry", { apiHeaders: { "IDEMPOTENCY-KEY": "my-key" } }],
  ])("is the caller's when given as %s", async (_, extra) => {
    await Sandbox.create({ apiUrl: gw.url, ...extra });
    expect(keys()).toEqual(["my-key"]);
  });

  it("raises on a dropped answer and sends nothing again", async () => {
    gw.lose = ["drop"];
    await expect(Sandbox.create({ apiUrl: gw.url })).rejects.toThrow();
    expect(keys()).toHaveLength(1);
    expect(gw.sandboxes.size).toBe(1);
  });

  // No answer at all, with the wait on and off: the error is still fetch's, and its key gets the sandbox the
  // first attempt made.
  it.each([undefined, 0])("names the key of a dropped answer (wait %s)", async (waitForCapacityMs) => {
    gw.lose = ["drop"];
    const error = await Sandbox.create({ apiUrl: gw.url, waitForCapacityMs }).catch((e) => e);
    const [key] = keys();
    expect(error).toBeInstanceOf(TypeError);
    expect(error.idempotencyKey).toBe(key);
    expect(error.message).toContain(key);
    const again = await Sandbox.create({ apiUrl: gw.url, idempotencyKey: error.idempotencyKey });
    expect([...gw.sandboxes.keys()]).toEqual([again.sandboxId]);
  });

  it("names the key on a timeout's DOMException, whose message is a getter", () => {
    const timeout = new DOMException("The operation was aborted due to timeout", "TimeoutError");
    expect(withKey(timeout, "k")).toBe(timeout);
    expect(timeout).toMatchObject({ name: "TimeoutError", idempotencyKey: "k" });
    expect(timeout.message).toContain("Idempotency-Key: k");
  });
});
