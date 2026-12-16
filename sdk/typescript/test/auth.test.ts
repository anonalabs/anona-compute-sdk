import { AuthenticationError } from "e2b";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { Sandbox } from "../src/index.js";
import { KEYS_URL } from "../src/auth.js";

const VARS = ["E2B_API_KEY", "E2B_DOMAIN", "E2B_API_URL", "ANONA_API_KEY", "ANONA_DOMAIN", "ANONA_API_URL"];
let saved: Record<string, string | undefined> = {};

beforeEach(() => {
  saved = Object.fromEntries(VARS.map((v) => [v, process.env[v]]));
  for (const v of VARS) delete process.env[v];
});

afterEach(() => {
  for (const v of VARS) {
    if (saved[v] === undefined) delete process.env[v];
    else process.env[v] = saved[v];
  }
});

describe("missing API key", () => {
  it("points at the Anona dashboard, not E2B's", async () => {
    const err = await Sandbox.create("base", { waitForCapacityMs: 0 }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(AuthenticationError);
    const msg = (err as Error).message;
    expect(msg).toContain(KEYS_URL);
    expect(msg).toContain("ANONA_API_KEY");
    expect(msg).not.toContain("e2b.dev");
  });

  it("keeps E2B's message against E2B's own cloud", async () => {
    process.env.E2B_DOMAIN = "e2b.app";
    const err = await Sandbox.create("base", { waitForCapacityMs: 0 }).catch((e: unknown) => e);
    expect((err as Error).message).toContain("e2b.dev/dashboard");
  });
});
