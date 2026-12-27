// updateNetwork sends allowPublicTraffic and maskRequestHost, and refuses keys it would drop. The stock e2b SDK
// drops every key it does not know and sends the rest, and an update replaces the whole outbound policy:
// updateNetwork({ allowPublicTraffic: false }) used to send an empty policy, clearing the sandbox's allow and deny
// lists and leaving it public.
import { InvalidArgumentError } from "e2b";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { Sandbox } from "../src/index.js";
import { API_KEY, FakeGateway } from "./fake-gateway.js";

let gw: FakeGateway;
let savedKey: string | undefined;

beforeEach(async () => {
  savedKey = process.env.ANONA_API_KEY;
  process.env.ANONA_API_KEY = API_KEY;
  gw = await new FakeGateway().start();
});

afterEach(async () => {
  if (savedKey === undefined) delete process.env.ANONA_API_KEY;
  else process.env.ANONA_API_KEY = savedKey;
  await gw.stop();
});

describe("updateNetwork", () => {
  it("turns public access off with the ingress setting alone", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    gw.sandboxes.get(sbx.sandboxId)!.allowPublicTraffic = true;
    await sbx.updateNetwork({ allowPublicTraffic: false });
    expect(gw.networkUpdates.at(-1)).toEqual({ id: sbx.sandboxId, body: { allowPublicTraffic: false } });
    const last = gw.requests.at(-1)!;
    expect([last.method, last.path, last.headers["x-api-key"]]).toEqual(["PUT", `/sandboxes/${sbx.sandboxId}/network`, API_KEY]);
    expect((await sbx.getAccess()).allowPublicTraffic).toBe(false);
  });

  it("works by sandbox id", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    gw.sandboxes.get(sbx.sandboxId)!.allowPublicTraffic = true;
    await Sandbox.updateNetwork(sbx.sandboxId, { allowPublicTraffic: false }, { apiUrl: gw.url, apiKey: API_KEY } as never);
    expect(gw.networkUpdates.at(-1)).toEqual({ id: sbx.sandboxId, body: { allowPublicTraffic: false } });
  });

  it("surfaces the API's refusal to turn public access on", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    await expect(sbx.updateNetwork({ allowPublicTraffic: true })).rejects.toThrow(/turned off on a running sandbox but not on/);
  });

  it("refuses unknown keys, a mix with egress fields and a non-boolean, before any request", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    const sent = gw.requests.length;
    for (const network of [{ allow_public_traffic: false }, { public: false }, { allowPublicTraffic: false, nope: 1 }]) {
      await expect(sbx.updateNetwork(network as never)).rejects.toThrow(/nothing was sent/);
    }
    await expect(sbx.updateNetwork({ allowPublicTraffic: false, denyOut: ["8.8.8.8/32"] } as never)).rejects.toThrow(/in its own updateNetwork call/);
    await expect(sbx.updateNetwork({ allowPublicTraffic: "no" } as never)).rejects.toThrow(InvalidArgumentError);
    await expect(sbx.updateNetwork({ maskRequestHost: true } as never)).rejects.toThrow(/must be a string/);
    expect(gw.requests.length).toBe(sent);
  });

  it("leaves an egress-only update to the stock SDK", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    await sbx.updateNetwork({ denyOut: ["8.8.8.8/32"] });
    expect(gw.networkUpdates.at(-1)!.body).toEqual({ denyOut: ["8.8.8.8/32"] });
  });

  it("sends maskRequestHost as a string", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    await sbx.updateNetwork({ maskRequestHost: "localhost:${PORT}" });
    expect(gw.networkUpdates.at(-1)!.body).toEqual({ maskRequestHost: "localhost:${PORT}" });
    gw.sandboxes.get(sbx.sandboxId)!.allowPublicTraffic = true;
    await sbx.updateNetwork({ allowPublicTraffic: false, maskRequestHost: "localhost:${PORT}" });
    expect(gw.networkUpdates.at(-1)!.body).toEqual({ allowPublicTraffic: false, maskRequestHost: "localhost:${PORT}" });
  });

  it("treats undefined and null as not set", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    gw.sandboxes.get(sbx.sandboxId)!.allowPublicTraffic = true;
    await sbx.updateNetwork({ allowPublicTraffic: false, maskRequestHost: undefined });
    expect(gw.networkUpdates.at(-1)!.body).toEqual({ allowPublicTraffic: false });
    await sbx.updateNetwork({ denyOut: ["8.8.8.8/32"], maskRequestHost: null } as never);
    expect(gw.networkUpdates.at(-1)!.body).toEqual({ denyOut: ["8.8.8.8/32"] });
  });

  it("refuses an update whose only keys are unset ingress values", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    const sent = gw.requests.length;
    for (const network of [{ allowPublicTraffic: undefined }, { allowPublicTraffic: undefined, maskRequestHost: undefined }]) {
      await expect(sbx.updateNetwork(network)).rejects.toThrow(/nothing is set in this update; nothing was sent/);
    }
    expect(gw.requests.length).toBe(sent); // no request was made
    // A plain {} is still the stock SDK's empty update.
    await sbx.updateNetwork({});
    expect(gw.requests.length).toBe(sent + 1);
  });
});
