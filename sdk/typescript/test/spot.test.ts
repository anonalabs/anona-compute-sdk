import { describe, expect, it } from "vitest";

import { SIZE_METADATA_KEY, SPOT_METADATA_KEY, interruption, isSpot, withSize, withSpot } from "../src/index.js";

describe("spot sandboxes", () => {
  it("puts spot in create metadata, keeping the rest", () => {
    expect(withSpot({ timeoutMs: 60_000, metadata: { job: "1" } })).toEqual({
      timeoutMs: 60_000,
      metadata: { job: "1", [SPOT_METADATA_KEY]: "spot" },
    });
    expect(withSpot()).toEqual({ metadata: { "anona.capacity": "spot" } });
  });

  it("composes with withSize", () => {
    expect(withSpot(withSize("small", { timeoutMs: 1 }))).toEqual({
      timeoutMs: 1,
      metadata: { [SIZE_METADATA_KEY]: "small", [SPOT_METADATA_KEY]: "spot" },
    });
  });

  it("reads the interruption state from info or metadata", () => {
    const metadata = {
      [SPOT_METADATA_KEY]: "spot",
      "anona.interruption": "notice",
      "anona.interruption_since": "2026-12-01T10:00:00Z",
      "anona.interrupt_at": "2026-12-01T10:02:00Z",
    };
    const got = interruption({ metadata });
    expect(got.level).toBe("notice");
    expect(got.since?.toISOString()).toBe("2026-12-01T10:00:00.000Z");
    expect(got.interruptAt?.toISOString()).toBe("2026-12-01T10:02:00.000Z");
    expect(interruption(metadata)).toEqual(got);
    expect(isSpot({ metadata })).toBe(true);
  });

  it("reports no warning when there is none or the value is unknown", () => {
    expect(interruption({ metadata: {} })).toEqual({ level: null, since: null, interruptAt: null });
    expect(interruption(undefined).level).toBeNull();
    expect(interruption({ "anona.interruption": "bogus" }).level).toBeNull();
    const risk = interruption({ "anona.interruption": "risk", "anona.interruption_since": "nope" });
    expect(risk).toEqual({ level: "risk", since: null, interruptAt: null });
    expect(isSpot({ metadata: {} })).toBe(false);
    expect(isSpot(null)).toBe(false);
  });
});
