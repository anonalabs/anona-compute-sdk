// The once-per-setting warning when two variables for one setting disagree.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { resetEnvWarnings } from "../src/config.js";
import { Sandbox, applyEnv, configure } from "../src/index.js";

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
      "anona-compute: E2B_API_KEY and ANONA_COMPUTE_API_KEY are both set with different values; " +
        "using E2B_API_KEY. From 0.6.0 ANONA_COMPUTE_API_KEY will be used. Set only one of them.",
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
    expect(m[0]).toContain("ANONA_API_URL and ANONA_COMPUTE_API_URL are both set");
    expect(m[0]).toContain("using ANONA_API_URL");
    expect(m[1]).toContain("ANONA_DOMAIN and ANONA_COMPUTE_DOMAIN are both set");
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
    expect(messages()[0]).toContain("ANONA_DOMAIN and ANONA_COMPUTE_DOMAIN");
  });

  it("names every set variable in a three-way conflict", () => {
    const e: Record<string, string | undefined> = { E2B_API_KEY: KEY_C, ANONA_API_KEY: KEY_A, ANONA_COMPUTE_API_KEY: KEY_B };
    applyEnv(e);
    expect(messages()).toHaveLength(1);
    expect(messages()[0]).toMatch(
      /^anona-compute: E2B_API_KEY, ANONA_API_KEY and ANONA_COMPUTE_API_KEY are all set with different values; using E2B_API_KEY\. From 0\.6\.0 ANONA_COMPUTE_API_KEY will be used\./,
    );
    for (const k of [KEY_A, KEY_B, KEY_C]) expect(messages()[0]).not.toContain(k);
    expect(e.E2B_API_KEY).toBe(KEY_C);
  });

  it("applyEnv names the winner before copying it", () => {
    const e: Record<string, string | undefined> = { ANONA_API_KEY: KEY_A, ANONA_COMPUTE_API_KEY: KEY_B };
    applyEnv(e);
    expect(messages()[0]).toContain("using ANONA_API_KEY");
    expect(e.E2B_API_KEY).toBe(KEY_A);
  });

  it("falls back to console.warn without process.emitWarning", () => {
    emit.mockRestore();
    const original = process.emitWarning;
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    (process as { emitWarning?: unknown }).emitWarning = undefined;
    try {
      applyEnv({ ANONA_DOMAIN: "a.test", ANONA_COMPUTE_DOMAIN: "b.test" });
      expect(warn).toHaveBeenCalledTimes(1);
      expect(String(warn.mock.calls[0]?.[0])).toContain("using ANONA_DOMAIN");
    } finally {
      process.emitWarning = original;
      warn.mockRestore();
      emit = vi.spyOn(process, "emitWarning").mockImplementation(() => {});
    }
  });

  it("names an E2B variable holding the SDK's own copy as a copy", () => {
    process.env.ANONA_API_KEY = KEY_A;
    configure();
    expect(process.env.E2B_API_KEY).toBe(KEY_A);
    expect(emit).not.toHaveBeenCalled();
    process.env.ANONA_API_KEY = KEY_B; // rotated after the copy
    Sandbox.connectionDefaults();
    expect(messages()).toEqual([
      "anona-compute: E2B_API_KEY and ANONA_API_KEY are both set with different values; " +
        "using E2B_API_KEY (copied from ANONA_API_KEY earlier in this process). " +
        "From 0.6.0 ANONA_API_KEY will be used. Set only one of them.",
    ]);
    for (const k of [KEY_A, KEY_B]) expect(messages()[0]).not.toContain(k);
  });

  it("names a value the user set over the copy plainly", () => {
    process.env.ANONA_API_KEY = KEY_A;
    configure();
    process.env.E2B_API_KEY = KEY_C;
    Sandbox.connectionDefaults();
    expect(messages()).toHaveLength(1);
    expect(messages()[0]).toContain("using E2B_API_KEY.");
    expect(messages()[0]).not.toContain("copied");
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
    expect(messages()[0]).toContain("ANONA_API_KEY and ANONA_COMPUTE_API_KEY are both set");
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
    expect(String(warn.mock.calls[0]?.[0])).toContain("using ANONA_DOMAIN");
    warn.mockRestore();
  });

  // Every pair and the triple, for each setting: the name used today and the one 0.6.0 will use.
  const SETTINGS: Record<string, [string, string][]> = {
    apiKey: [
      ["E2B_API_KEY", KEY_A],
      ["ANONA_API_KEY", KEY_B],
      ["ANONA_COMPUTE_API_KEY", KEY_C],
    ],
    domain: [
      ["E2B_DOMAIN", "a.test"],
      ["ANONA_DOMAIN", "b.test"],
      ["ANONA_COMPUTE_DOMAIN", "c.test"],
    ],
    apiUrl: [
      ["E2B_API_URL", "https://api.a.test"],
      ["ANONA_API_URL", "https://api.b.test"],
      ["ANONA_COMPUTE_API_URL", "https://api.c.test"],
    ],
  };
  const COMBOS = [[0, 1], [0, 2], [1, 2], [0, 1, 2]];
  for (const [setting, all] of Object.entries(SETTINGS)) {
    for (const combo of COMBOS) {
      const pairs = combo.map((i) => all[i] as [string, string]);
      const names = pairs.map(([n]) => n);
      it(`${setting}: ${names.join(" + ")} names today's variable and 0.6.0's`, () => {
        applyEnv(Object.fromEntries(pairs));
        const listed =
          names.length === 2
            ? `${names[0]} and ${names[1]} are both set`
            : `${names[0]}, ${names[1]} and ${names[2]} are all set`;
        expect(messages()).toEqual([
          `anona-compute: ${listed} with different values; using ${names[0]}. ` +
            `From 0.6.0 ${names[names.length - 1]} will be used. Set only one of them.`,
        ]);
        for (const [, v] of pairs) expect(messages()[0]).not.toContain(v);
      });
    }
  }
});
