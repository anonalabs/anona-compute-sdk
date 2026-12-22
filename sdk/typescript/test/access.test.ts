// Preview links, public ports and rename reach the gateway's /v1/sandboxes/{id} routes.
import { InvalidArgumentError, NotFoundError } from "e2b";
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

describe("preview links", () => {
  it("creates a link with a ttl, and one hour by default", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    const link = await sbx.createPreviewLink(3000, { ttl: 900 });
    expect(link.sandboxId).toBe(sbx.sandboxId);
    expect(link.port).toBe(3000);
    expect(link.url).toMatch(new RegExp(`^https://3000-${sbx.sandboxId}\\..*anona_sig=`));
    expect(link.expiresAt).toMatch(/Z$/);
    const last = gw.requests.at(-1)!;
    expect(last.method).toBe("POST");
    expect(last.path).toBe(`/v1/sandboxes/${sbx.sandboxId}/preview-links`);
    expect(last.body).toEqual({ port: 3000, ttlSeconds: 900 });
    expect(last.headers["x-api-key"]).toBe(API_KEY);
    await sbx.createPreviewLink(8080);
    expect(gw.requests.at(-1)!.body).toEqual({ port: 8080, ttlSeconds: 3600 });
  });

  it("creates a link by sandbox id", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    const link = await Sandbox.createSandboxPreviewLink(sbx.sandboxId, 5173, { ttl: 60, apiUrl: gw.url });
    expect(link.port).toBe(5173);
    expect(gw.requests.at(-1)!.body).toEqual({ port: 5173, ttlSeconds: 60 });
  });

  it("refuses bad ports and ttls before the gateway, and an unknown sandbox", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    const sent = gw.requests.length;
    for (const port of [0, 65536, 49983, 49800, 3000.5]) {
      await expect(sbx.createPreviewLink(port)).rejects.toThrow(InvalidArgumentError);
    }
    for (const ttl of [59, 86401, 60.5]) {
      await expect(sbx.createPreviewLink(3000, { ttl })).rejects.toThrow(InvalidArgumentError);
    }
    expect(gw.requests.length).toBe(sent);
    await expect(Sandbox.createSandboxPreviewLink("nosuch", 3000, { apiUrl: gw.url })).rejects.toThrow(NotFoundError);
  });

  it("revokes every link", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    await expect(sbx.revokePreviewLinks()).resolves.toBeUndefined();
    expect(gw.requests.at(-1)!.path).toBe(`/v1/sandboxes/${sbx.sandboxId}/preview-links:revoke-all`);
    await Sandbox.revokeSandboxPreviewLinks(sbx.sandboxId, { apiUrl: gw.url });
    expect(gw.revoked).toEqual([sbx.sandboxId, sbx.sandboxId]);
    await expect(Sandbox.revokeSandboxPreviewLinks("nosuch", { apiUrl: gw.url })).rejects.toThrow(NotFoundError);
  });
});

describe("public ports", () => {
  it("opens, lists and closes ports", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    expect(await sbx.getAccess()).toEqual({
      sandboxId: sbx.sandboxId,
      allowPublicTraffic: false,
      publicPorts: [],
      idlePauseMinutes: 0,
    });
    await sbx.makePortPublic(8080);
    expect((await sbx.makePortPublic(3000)).publicPorts).toEqual([3000, 8080]);
    const last = gw.requests.at(-1)!;
    expect(last.method).toBe("PUT");
    expect(last.path).toBe(`/v1/sandboxes/${sbx.sandboxId}/ports/3000`);
    expect(last.body).toEqual({ public: true });
    expect((await sbx.makePortPrivate(8080)).publicPorts).toEqual([3000]);
    expect(gw.requests.at(-1)!.body).toEqual({ public: false });
    expect((await Sandbox.getSandboxAccess(sbx.sandboxId, { apiUrl: gw.url })).publicPorts).toEqual([3000]);
    expect((await Sandbox.makeSandboxPortPrivate(sbx.sandboxId, 3000, { apiUrl: gw.url })).publicPorts).toEqual([]);
    expect((await Sandbox.makeSandboxPortPublic(sbx.sandboxId, 9000, { apiUrl: gw.url })).publicPorts).toEqual([9000]);
  });

  it("is refused on Free, but closing still works", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    gw.plan = "free";
    // The error class is left loose on purpose: the status and message are the contract here.
    await expect(sbx.makePortPublic(8080)).rejects.toThrow(/403: on the Free plan every port/);
    expect((await sbx.makePortPrivate(8080)).publicPorts).toEqual([]);
    await expect(sbx.makePortPublic(49983)).rejects.toThrow(InvalidArgumentError);
    await expect(Sandbox.getSandboxAccess("nosuch", { apiUrl: gw.url })).rejects.toThrow(NotFoundError);
  });
});

describe("rename", () => {
  it("renames and removes the name", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    expect(await sbx.rename("  nightly-eval ")).toBe("nightly-eval");
    const last = gw.requests.at(-1)!;
    expect(last.method).toBe("PUT");
    expect(last.path).toBe(`/v1/sandboxes/${sbx.sandboxId}/name`);
    expect(last.body).toEqual({ name: "  nightly-eval " });
    expect(await Sandbox.renameSandbox(sbx.sandboxId, "", { apiUrl: gw.url })).toBe("");
  });

  it("passes on the gateway's refusal", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    await expect(sbx.rename("-bad")).rejects.toThrow(InvalidArgumentError);
    await expect(sbx.rename("-bad")).rejects.toThrow(/1 to 64/);
    await expect(sbx.rename(undefined as unknown as string)).rejects.toThrow(InvalidArgumentError);
    await expect(Sandbox.renameSandbox("nosuch", "x", { apiUrl: gw.url })).rejects.toThrow(NotFoundError);
  });
});
