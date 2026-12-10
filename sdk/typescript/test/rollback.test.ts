// sandbox.rollback and Sandbox.rollbackSandbox reach POST /sandboxes/{id}/rollback.
import { InvalidArgumentError, NotFoundError, SandboxError } from "e2b";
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

type Snapper = { createSnapshot: (o?: object) => Promise<{ snapshotId: string }> };
const snapshot = (sbx: Sandbox, opts?: object) => (sbx as unknown as Snapper).createSnapshot(opts);

describe.skipIf(typeof (Sandbox.prototype as unknown as Partial<Snapper>).createSnapshot !== "function")("rollback", () => {
  it("rolls back by id and by name", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    const info = await snapshot(sbx, { name: "ckpt" });
    for (const ref of [info.snapshotId, "ckpt"]) {
      const res = await sbx.rollback(ref);
      expect(res).toEqual({ sandboxId: sbx.sandboxId, snapshotId: info.snapshotId, status: "success" });
      const last = gw.requests.at(-1)!;
      expect(last.method).toBe("POST");
      expect(last.path).toBe(`/sandboxes/${sbx.sandboxId}/rollback`);
      expect(last.body).toEqual({ snapshotID: ref });
    }
  });

  it("rolls back by sandbox id", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    const info = await snapshot(sbx);
    const res = await Sandbox.rollbackSandbox(sbx.sandboxId, info.snapshotId, { apiUrl: gw.url });
    expect(res.sandboxId).toBe(sbx.sandboxId);
    expect(res.status).toBe("success");
  });

  it("refuses another sandbox's snapshot and names a kept checkpoint", async () => {
    const sbx = await Sandbox.create({ apiUrl: gw.url });
    const other = await Sandbox.create({ apiUrl: gw.url });
    const theirs = await snapshot(other);
    await expect(sbx.rollback(theirs.snapshotId)).rejects.toThrow(InvalidArgumentError);
    await expect(sbx.rollback("nosuch")).rejects.toThrow(NotFoundError);
    await expect(sbx.rollback("  ")).rejects.toThrow(InvalidArgumentError);
    const mine = await snapshot(sbx);
    gw.fail(`/sandboxes/${sbx.sandboxId}/rollback`, 500, {
      code: 500,
      error_code: "rollback_failed",
      checkpointID: "snap_x",
      message: "rolling back did not finish; kept as snapshot snap_x",
    });
    await expect(sbx.rollback(mine.snapshotId)).rejects.toThrow(SandboxError);
    gw.fail(`/sandboxes/${sbx.sandboxId}/rollback`, 500, { code: 500, message: "kept as snapshot snap_x" });
    await expect(sbx.rollback(mine.snapshotId)).rejects.toThrow(/snap_x/);
  });
});
