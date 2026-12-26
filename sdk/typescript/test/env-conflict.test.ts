// The once-per-setting warning when two variables for one setting disagree.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { resetEnvWarnings } from "../src/config.js";
import { AnonaCredentialError, Sandbox, applyEnv, configure } from "../src/index.js";

const VARS = [
  "E2B_API_KEY",
  "E2B_DOMAIN",
  "E2B_API_URL",
  "ANONA_API_KEY",
  "ANONA_DOMAIN",
  "ANONA_API_URL",
  "ANONA_COMPUTE_API_KEY",
  "ANONA_COMPUTE_DOMAIN",
  "ANONA_COMPUTE_API_URL",
];
const KEY_A = "ac_" + "aa".repeat(20);
const KEY_B = "ac_" + "bb".repeat(20);
const KEY_C = "e2b_" + "cc".repeat(20);
const MEMORY_KEY = "anona_mem_" + "dd".repeat(20);

let saved: Record<string, string | undefined> = {};
let emit: ReturnType<typeof vi.spyOn>;

beforeEach(() => {
  saved = Object.fromEntries(VARS.map((v) => [v, process.env[v]]));
  for (const v of VARS) delete process.env[v];
  resetEnvWarnings();
  emit = vi.spyOn(process, "emitWarning").mockImplementation(() => {});
});

afterEach(() => {
  for (const v of VARS) {
    if (saved[v] === undefined) delete process.env[v];
    else process.env[v] = saved[v];
  }
  emit.mockRestore();
  resetEnvWarnings();
});

function messages(): string[] {
  return emit.mock.calls.map((c: unknown[]) => String(c[0]));
}

describe("env conflict warning", () => {
  it("warns once, naming both variables and the winner but no value", () => {
    process.env.E2B_API_KEY = KEY_A;
    process.env.ANONA_COMPUTE_API_KEY = KEY_B;
    Sandbox.connectionDefaults();
    expect(messages()).toEqual([
      "anona-compute: ANONA_COMPUTE_API_KEY and E2B_API_KEY are both set with different values; " +
        "using ANONA_COMPUTE_API_KEY. Set only one of them.",
    ]);
    expect(emit.mock.calls[0][1]).toEqual({ type: "AnonaConfigWarning", code: "ANONA_ENV_CONFLICT" });
    expect(messages()[0]).not.toContain(KEY_A);
    expect(messages()[0]).not.toContain(KEY_B);
    Sandbox.connectionDefaults();
    expect(emit).toHaveBeenCalledTimes(1);
  });

  it("warns for each setting on its own", () => {
    process.env.ANONA_DOMAIN = "a.test";
    process.env.ANONA_COMPUTE_DOMAIN = "b.test";
    process.env.ANONA_API_URL = "https://api.a.test";
    process.env.ANONA_COMPUTE_API_URL = "https://api.b.test";
    Sandbox.connectionDefaults();
    const m = messages().sort();
    expect(m).toHaveLength(2);
    expect(m[0]).toContain("ANONA_COMPUTE_API_URL and ANONA_API_URL are both set");
    expect(m[0]).toContain("using ANONA_COMPUTE_API_URL");
    expect(m[1]).toContain("ANONA_COMPUTE_DOMAIN and ANONA_DOMAIN are both set");
    expect(m.join(" ")).not.toMatch(/[ab]\.test/);
  });

  it("does not warn when the values are equal", () => {
    for (const v of ["E2B_API_KEY", "ANONA_API_KEY", "ANONA_COMPUTE_API_KEY"]) process.env[v] = KEY_A;
    process.env.ANONA_DOMAIN = "a.test";
    process.env.ANONA_COMPUTE_DOMAIN = "a.test";
    Sandbox.connectionDefaults();
    expect(emit).not.toHaveBeenCalled();
  });

  it("does not count an Anona Memory key in ANONA_API_KEY", () => {
    process.env.ANONA_API_KEY = MEMORY_KEY;
    process.env.ANONA_COMPUTE_API_KEY = KEY_B;
    Sandbox.connectionDefaults();
    expect(emit).not.toHaveBeenCalled();
    process.env.ANONA_API_KEY = KEY_A; // a compute key there does count
    Sandbox.connectionDefaults();
    expect(emit).toHaveBeenCalledTimes(1);
  });

  it("does not warn about a setting passed as an option, for that call only", () => {
    process.env.ANONA_API_KEY = KEY_A;
    process.env.ANONA_COMPUTE_API_KEY = KEY_B;
    process.env.ANONA_DOMAIN = "a.test";
    process.env.ANONA_COMPUTE_DOMAIN = "b.test";
    Sandbox.connectionDefaults({ apiKey: KEY_C, domain: "c.test" });
    expect(emit).not.toHaveBeenCalled();
    Sandbox.connectionDefaults();
    expect(emit).toHaveBeenCalledTimes(2);
  });

  it("does not warn about a setting passed to configure()", () => {
    process.env.ANONA_API_KEY = KEY_A;
    process.env.ANONA_COMPUTE_API_KEY = KEY_B;
    process.env.ANONA_DOMAIN = "a.test";
    process.env.ANONA_COMPUTE_DOMAIN = "b.test";
    configure({ apiKey: KEY_C });
    Sandbox.connectionDefaults();
    // The key was passed, so only the domain, which was not, is warned about.
    expect(messages()).toHaveLength(1);
    expect(messages()[0]).toContain("ANONA_COMPUTE_DOMAIN and ANONA_DOMAIN");
  });

  it("names every set variable in a three-way conflict", () => {
    process.env.E2B_API_KEY = KEY_C;
    process.env.ANONA_API_KEY = KEY_A;
    process.env.ANONA_COMPUTE_API_KEY = KEY_B;
    Sandbox.connectionDefaults();
    expect(messages()).toHaveLength(1);
    expect(messages()[0]).toMatch(
      /^anona-compute: ANONA_COMPUTE_API_KEY, ANONA_API_KEY and E2B_API_KEY are all set with different values; using ANONA_COMPUTE_API_KEY\./,
    );
    for (const k of [KEY_A, KEY_B, KEY_C]) expect(messages()[0]).not.toContain(k);
  });

  it("applyEnv refuses to replace a different E2B_API_KEY", () => {
    // Copying would replace the user's own E2B_API_KEY for the whole process
    // (child processes too), so configure()/applyEnv refuse instead.
    const e: Record<string, string | undefined> = { E2B_API_KEY: KEY_C, ANONA_API_KEY: KEY_A, ANONA_COMPUTE_API_KEY: KEY_B };
    const before = { ...e };
    let err: unknown;
    try {
      applyEnv(e);
    } catch (x) {
      err = x;
    }
    expect(err).toBeInstanceOf(AnonaCredentialError);
    const msg = (err as Error).message;
    expect(msg).toMatch(
      /^anona-compute: ANONA_COMPUTE_API_KEY, ANONA_API_KEY and E2B_API_KEY are all set with different values\./,
    );
    expect(msg).toContain("unset ANONA_COMPUTE_API_KEY and ANONA_API_KEY to use E2B_API_KEY");
    for (const k of [KEY_A, KEY_B, KEY_C]) expect(msg).not.toContain(k);
    expect(e).toEqual(before);
  });

  it("applyEnv names the winner before copying it", () => {
    const e: Record<string, string | undefined> = { ANONA_API_KEY: KEY_A, ANONA_COMPUTE_API_KEY: KEY_B };
    applyEnv(e);
    expect(messages()[0]).toContain("using ANONA_COMPUTE_API_KEY");
    expect(e.E2B_API_KEY).toBe(KEY_B);
  });

  it("falls back to console.warn without process.emitWarning", () => {
    emit.mockRestore();
    const original = process.emitWarning;
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    (process as { emitWarning?: unknown }).emitWarning = undefined;
    try {
      applyEnv({ ANONA_DOMAIN: "a.test", ANONA_COMPUTE_DOMAIN: "b.test" });
      expect(warn).toHaveBeenCalledTimes(1);
      expect(String(warn.mock.calls[0]?.[0])).toContain("using ANONA_COMPUTE_DOMAIN");
    } finally {
      process.emitWarning = original;
      warn.mockRestore();
      emit = vi.spyOn(process, "emitWarning").mockImplementation(() => {});
    }
  });

  it("does not count an E2B variable holding the SDK's own copy", () => {
    process.env.ANONA_API_KEY = KEY_A;
    configure();
    expect(process.env.E2B_API_KEY).toBe(KEY_A);
    expect(emit).not.toHaveBeenCalled();
    process.env.ANONA_API_KEY = KEY_B; // rotated after the copy
    Sandbox.connectionDefaults();
    expect(emit).not.toHaveBeenCalled();
    configure();
    expect(process.env.E2B_API_KEY).toBe(KEY_B); // and the copy follows the rotation
  });

  it("counts a value the user set over the copy", () => {
    process.env.ANONA_API_KEY = KEY_A;
    configure();
    process.env.E2B_API_KEY = KEY_C;
    Sandbox.connectionDefaults();
    expect(messages()).toEqual([
      "anona-compute: ANONA_API_KEY and E2B_API_KEY are both set with different values; " +
        "using ANONA_API_KEY. Set only one of them.",
    ]);
  });

  it("does not let an empty option suppress the warning", () => {
    process.env.E2B_API_KEY = KEY_A;
    process.env.ANONA_COMPUTE_API_KEY = KEY_B;
    Sandbox.connectionDefaults({ apiKey: "" }); // E2B reads the variable for ""
    expect(messages()).toHaveLength(1);
    resetEnvWarnings();
    emit.mockClear();
    // configure({ apiKey: "" }) empties E2B_API_KEY; the conflict left is between the other two.
    process.env.ANONA_API_KEY = KEY_C;
    configure({ apiKey: "" });
    expect(messages()).toHaveLength(1);
    expect(messages()[0]).toContain("ANONA_COMPUTE_API_KEY and ANONA_API_KEY are both set");
  });

  it("does not count empty variables", () => {
    process.env.E2B_API_KEY = "";
    process.env.ANONA_API_KEY = "";
    process.env.ANONA_COMPUTE_API_KEY = KEY_B;
    process.env.E2B_DOMAIN = "";
    process.env.ANONA_COMPUTE_DOMAIN = "b.test";
    Sandbox.connectionDefaults();
    expect(emit).not.toHaveBeenCalled();
  });

  it("works with no process global at all", () => {
    emit.mockRestore();
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    vi.stubGlobal("process", undefined);
    try {
      expect(() => configure()).not.toThrow();
      expect(() => applyEnv({ ANONA_DOMAIN: "a.test", ANONA_COMPUTE_DOMAIN: "b.test" })).not.toThrow();
      expect(() => Sandbox.connectionDefaults()).not.toThrow();
    } finally {
      vi.unstubAllGlobals();
      emit = vi.spyOn(process, "emitWarning").mockImplementation(() => {});
    }
    expect(warn).toHaveBeenCalledTimes(1);
    expect(String(warn.mock.calls[0]?.[0])).toContain("using ANONA_COMPUTE_DOMAIN");
    warn.mockRestore();
  });

  // Every pair and the triple, for each setting, listed in reading order: the first is used.
  const SETTINGS: Record<string, [string, string][]> = {
    apiKey: [
      ["ANONA_COMPUTE_API_KEY", KEY_C],
      ["ANONA_API_KEY", KEY_B],
      ["E2B_API_KEY", KEY_A],
    ],
    domain: [
      ["ANONA_COMPUTE_DOMAIN", "c.test"],
      ["ANONA_DOMAIN", "b.test"],
      ["E2B_DOMAIN", "a.test"],
    ],
    apiUrl: [
      ["ANONA_COMPUTE_API_URL", "https://api.c.test"],
      ["ANONA_API_URL", "https://api.b.test"],
      ["E2B_API_URL", "https://api.a.test"],
    ],
  };
  const E2B: Record<string, string> = { apiKey: "E2B_API_KEY", domain: "E2B_DOMAIN", apiUrl: "E2B_API_URL" };
  const COMBOS = [[0, 1], [0, 2], [1, 2], [0, 1, 2]];
  for (const [setting, all] of Object.entries(SETTINGS)) {
    for (const combo of COMBOS) {
      const pairs = combo.map((i) => all[i] as [string, string]);
      const names = pairs.map(([n]) => n);
      it(`${setting}: ${names.join(" + ")} names the Anona variable used`, () => {
        const e: Record<string, string | undefined> = Object.fromEntries(pairs);
        if (setting === "apiKey" && names.includes("E2B_API_KEY")) {
          // A different E2B_API_KEY beside an Anona key: applyEnv refuses to replace it.
          expect(() => applyEnv(e)).toThrow(AnonaCredentialError);
          expect(e).toEqual(Object.fromEntries(pairs));
          return;
        }
        applyEnv(e);
        const listed =
          names.length === 2
            ? `${names[0]} and ${names[1]} are both set`
            : `${names[0]}, ${names[1]} and ${names[2]} are all set`;
        expect(messages()).toEqual([
          `anona-compute: ${listed} with different values; using ${names[0]}. Set only one of them.`,
        ]);
        expect(messages()[0]).not.toContain("0.6.0");
        for (const [, v] of pairs) expect(messages()[0]).not.toContain(v);
        expect(e[E2B[setting] as string]).toBe(pairs[0]?.[1]); // the stock SDK reads the winner
      });
    }
  }
});
