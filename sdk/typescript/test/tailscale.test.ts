import { describe, expect, it } from "vitest";

import { API_KEY, FakeGateway } from "./fake-gateway.js";
import { Sandbox, SPOT_METADATA_KEY, TAILSCALE_METADATA_KEY, tailscaleStatus, withSpot, withTailscale } from "../src/index.js";

describe("tailscale sandboxes", () => {
  it("puts the join in create metadata, keeping the rest", () => {
    expect(withTailscale({ timeoutMs: 60_000, metadata: { job: "1" } })).toEqual({
      timeoutMs: 60_000,
      metadata: { job: "1", [TAILSCALE_METADATA_KEY]: "true" },
    });
    expect(withTailscale()).toEqual({ metadata: { "anona.tailscale": "true" } });
    expect(withTailscale(withSpot())).toEqual({
      metadata: { [SPOT_METADATA_KEY]: "spot", [TAILSCALE_METADATA_KEY]: "true" },
    });
  });

  it("reads the membership from info or metadata", () => {
    const metadata = { "anona.tailscale.state": "joined", "anona.tailscale.ip": "100.64.0.7" };
    expect(tailscaleStatus({ metadata })).toEqual({ state: "joined", ip: "100.64.0.7" });
    expect(tailscaleStatus(metadata)).toEqual({ state: "joined", ip: "100.64.0.7" });
    expect(tailscaleStatus({ metadata: {} })).toEqual({ state: null, ip: null });
    expect(tailscaleStatus(undefined).state).toBeNull();
    expect(tailscaleStatus({ "anona.tailscale.state": "bogus" }).state).toBeNull();
  });

  it("create({ tailscale: true }) sends the metadata", async () => {
    const saved = { key: process.env.ANONA_API_KEY };
    process.env.ANONA_API_KEY = API_KEY;
    const gw = await new FakeGateway().start();
    try {
      await Sandbox.create("base", { apiUrl: gw.url, retries: 0, tailscale: true, metadata: { a: "b" } });
      await Sandbox.create({ apiUrl: gw.url, retries: 0 });
      const bodies = gw.requests
        .filter((r) => r.method === "POST" && r.path === "/v2/sandboxes")
        .map((r) => r.body as { metadata?: Record<string, string>; tailscale?: unknown });
      expect(bodies[0]?.metadata).toEqual({ a: "b", [TAILSCALE_METADATA_KEY]: "true" });
      expect(bodies[0]).not.toHaveProperty("tailscale");
      expect(bodies[1]?.metadata?.[TAILSCALE_METADATA_KEY]).toBeUndefined();
    } finally {
      await gw.stop();
      if (saved.key === undefined) delete process.env.ANONA_API_KEY;
      else process.env.ANONA_API_KEY = saved.key;
    }
  });
});
