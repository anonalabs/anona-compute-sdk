// The five minute request timeout of pause, connect, create and fork, and the
// state read after a cut call, against the fake gateway. The timeout is seen
// where e2b uses it: AbortSignal.timeout.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Sandbox } from "../src/index.js";
import { LIFECYCLE_TIMEOUT_MS, stateCheck } from "../src/lifecycle.js";
import { API_KEY, FakeGateway } from "./fake-gateway.js";

const VARS = ["E2B_API_KEY", "E2B_DOMAIN", "E2B_API_URL", "ANONA_API_KEY", "ANONA_API_URL"];
let saved: Record<string, string | undefined> = {};
let gw: FakeGateway;
const real = { ...stateCheck };

beforeEach(async () => {
  saved = Object.fromEntries(VARS.map((v) => [v, process.env[v]]));
  for (const v of VARS) delete process.env[v];
  process.env.ANONA_API_KEY = API_KEY;
  stateCheck.delaysMs = [0, 1];
  gw = await new FakeGateway().start();
  // For the by-ID pause, whose options type has no apiUrl.
  process.env.ANONA_API_URL = gw.url;
});

afterEach(async () => {
  for (const v of VARS) {
    if (saved[v] === undefined) delete process.env[v];
    else process.env[v] = saved[v];
  }
  Object.assign(stateCheck, real);
  vi.restoreAllMocks();
  await gw.stop();
});

const create = (opts: { requestTimeoutMs?: number } = {}) => Sandbox.create({ apiUrl: gw.url, ...opts });

/** The default request timeout of a sandbox object's later calls. */
const ownDefault = (s: unknown) => (s as { connectionConfig: { requestTimeoutMs?: number } }).connectionConfig.requestTimeoutMs;

/** The request timeouts e2b set while `run` ran. */
async function timeouts(run: () => Promise<unknown>): Promise<number[]> {
  const spy = vi.spyOn(AbortSignal, "timeout");
  await run();
  const seen = spy.mock.calls.map((c) => c[0]);
  spy.mockRestore();
  return seen;
}

describe("lifecycle request timeout", () => {
  it("is five minutes for create, pause, connect and fork", async () => {
    let sbx!: Sandbox;
    expect(await timeouts(async () => (sbx = await create()))).toEqual([LIFECYCLE_TIMEOUT_MS]);
    for (const call of [
      () => sbx.pause(),
      () => Sandbox.pause(sbx.sandboxId),
      () => sbx.betaPause(),
      () => sbx.connect(),
      () => Sandbox.connect(sbx.sandboxId, { apiUrl: gw.url }),
      () => sbx.fork(),
      () => Sandbox.fork(sbx.sandboxId, { apiUrl: gw.url }),
    ]) {
      expect(await timeouts(call)).toEqual([LIFECYCLE_TIMEOUT_MS]);
    }
  });

  it("leaves other calls and the sandbox's own setting alone", async () => {
    const sbx = await create();
    expect(ownDefault(sbx)).toBe(60_000);
    expect(await timeouts(() => sbx.getInfo())).toEqual([60_000]);
    const connected = await Sandbox.connect(sbx.sandboxId, { apiUrl: gw.url });
    expect(ownDefault(connected)).toBe(60_000);
    const [forked] = await sbx.fork();
    expect(ownDefault(forked)).toBe(60_000);
  });

  it.each([5_000, 60_000])("keeps a caller's %i ms from create", async (ms) => {
    const sbx = await create({ requestTimeoutMs: ms });
    for (const call of [() => sbx.pause(), () => sbx.connect(), () => sbx.fork()]) {
      expect(await timeouts(call)).toEqual([ms]);
    }
  });

  it("keeps a caller's value on the call, and 0 as no timeout", async () => {
    const sbx = await create();
    expect(await timeouts(() => sbx.pause({ requestTimeoutMs: 7_000 }))).toEqual([7_000]);
    expect(await timeouts(() => Sandbox.connect(sbx.sandboxId, { apiUrl: gw.url, requestTimeoutMs: 8_000 }))).toEqual([
      8_000,
    ]);
    expect(await timeouts(() => sbx.pause({ requestTimeoutMs: 0 }))).toEqual([]);
    expect(await timeouts(() => create({ requestTimeoutMs: 0 }))).toEqual([]);
  });
});

describe("a cut pause or connect", () => {
  const pausePath = (id: string) => `/sandboxes/${id}/pause`;
  const connectPath = (id: string) => `/v2/sandboxes/${id}/connect`;

  it("succeeds when the sandbox is paused, without sending the pause again", async () => {
    const sbx = await create();
    gw.cuts.set(pausePath(sbx.sandboxId), { applies: true });
    await expect(sbx.pause()).resolves.toBe(true);
    gw.cuts.set(pausePath(sbx.sandboxId), { applies: true });
    await expect(Sandbox.pause(sbx.sandboxId)).resolves.toBe(true);
    expect(gw.posts(pausePath(sbx.sandboxId))).toBe(2);
  });

  it("throws the original error when the sandbox is still running", async () => {
    const sbx = await create();
    gw.cuts.set(pausePath(sbx.sandboxId), { applies: false });
    await expect(sbx.pause()).rejects.toThrow("fetch failed");
    expect(gw.posts(pausePath(sbx.sandboxId))).toBe(1);
  });

  it("connects exactly once more once it is running, and has the traffic token", async () => {
    const sbx = await create();
    await sbx.pause();
    gw.sandboxes.get(sbx.sandboxId)!.trafficToken = "traffic-token";
    gw.cuts.set(connectPath(sbx.sandboxId), { applies: true });
    const connected = await Sandbox.connect(sbx.sandboxId, { apiUrl: gw.url });
    expect(connected.trafficAccessToken).toBe("traffic-token");
    expect(ownDefault(connected)).toBe(60_000);
    expect(gw.posts(connectPath(sbx.sandboxId))).toBe(2);
  });

  it("returns a connected sandbox without the token when the extra connect fails", async () => {
    const sbx = await create();
    await sbx.pause();
    gw.sandboxes.get(sbx.sandboxId)!.trafficToken = "traffic-token";
    gw.cuts.set(connectPath(sbx.sandboxId), { applies: true });
    gw.fail(connectPath(sbx.sandboxId), 500, { code: 500, message: "boom" });
    const connected = await Sandbox.connect(sbx.sandboxId, { apiUrl: gw.url });
    expect(connected.sandboxId).toBe(sbx.sandboxId);
    expect(connected.trafficAccessToken).toBeUndefined();
    expect(gw.posts(connectPath(sbx.sandboxId))).toBe(2);
    gw.cuts.set(connectPath(sbx.sandboxId), { applies: true });
    await expect(sbx.connect()).resolves.toBe(sbx);
    expect(gw.posts(connectPath(sbx.sandboxId))).toBe(4);
  });

  it("throws when a cut connect leaves the sandbox paused", async () => {
    const sbx = await create();
    await sbx.pause();
    gw.cuts.set(connectPath(sbx.sandboxId), { applies: false });
    await expect(Sandbox.connect(sbx.sandboxId, { apiUrl: gw.url })).rejects.toThrow("fetch failed");
    expect(gw.posts(connectPath(sbx.sandboxId))).toBe(1);
  });

  it("does not read the state after an HTTP error", async () => {
    const sbx = await create();
    gw.fail(pausePath(sbx.sandboxId), 500, { code: 500, message: "boom" });
    const before = gw.requests.length;
    await expect(sbx.pause()).rejects.toThrow("boom");
    expect(gw.requests.length).toBe(before + 1);
  });
});
