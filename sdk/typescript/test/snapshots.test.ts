// Named snapshots come from the E2B SDK unchanged: Sandbox inherits
// createSnapshot, listSnapshots, deleteSnapshot and create from a snapshot.
// These tests check that they reach the gateway's routes.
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

type WithSnapshots = typeof Sandbox & {
  listSnapshots?: (opts?: object) => { nextItems: () => Promise<{ snapshotId: string }[]> };
  deleteSnapshot?: (id: string, opts?: object) => Promise<boolean>;
};
const S = Sandbox as WithSnapshots;

describe.skipIf(typeof S.deleteSnapshot !== "function")("named snapshots", () => {
  it("create, list, create from, delete", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    const make = (sbx as unknown as { createSnapshot: (o?: object) => Promise<{ snapshotId: string; names: string[] }> }).createSnapshot;
    const info = await make.call(sbx, { name: "ckpt" });
    expect(info.snapshotId).toMatch(/^snap_/);
    expect(info.names).toEqual(["ckpt"]);
    expect(gw.requests.some((r) => r.method === "POST" && r.path === `/sandboxes/${sbx.sandboxId}/snapshots`)).toBe(true);

    const listed = await S.listSnapshots!({ apiUrl: gw.url }).nextItems();
    expect(listed.map((s) => s.snapshotId)).toEqual([info.snapshotId]);

    await Sandbox.create(info.snapshotId, { apiUrl: gw.url });
    const creates = gw.requests.filter((r) => r.method === "POST" && r.path === "/v2/sandboxes");
    expect((creates.at(-1)?.body as Record<string, unknown> | undefined)?.templateID).toBe(info.snapshotId);

    expect(await S.deleteSnapshot!(info.snapshotId, { apiUrl: gw.url })).toBe(true);
    expect(await S.deleteSnapshot!(info.snapshotId, { apiUrl: gw.url })).toBe(false);
  });
});
