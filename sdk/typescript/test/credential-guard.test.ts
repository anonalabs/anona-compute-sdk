// An Anona key is never sent to a host that only an E2B_* variable chose.
//
// The "other provider" is a local listener (`KeyRecorder`): an E2B_API_URL
// points straight at it (`http://127.0.0.1:<port>`), and an E2B_DOMAIN of
// `e2b.invalid` reaches it through the `proxy` option, which sees the `CONNECT`
// without anything resolving the name. No real host is contacted. Keys are
// compared, never printed.
import dc from "node:diagnostics_channel";
import type { Socket } from "node:net";

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { credentialRefusal, resetEnvWarnings } from "../src/config.js";
import { AnonaCredentialError, Sandbox, applyEnv, configure } from "../src/index.js";
import { runners } from "../src/runners.js";
import { KeyRecorder } from "./key-recorder.js";

const VARS = [
  "E2B_API_KEY",
  "E2B_DOMAIN",
  "E2B_API_URL",
  "E2B_SANDBOX_URL",
  "E2B_DEBUG",
  "ANONA_API_KEY",
  "ANONA_DOMAIN",
  "ANONA_API_URL",
  "ANONA_COMPUTE_API_KEY",
  "ANONA_COMPUTE_DOMAIN",
  "ANONA_COMPUTE_API_URL",
];
const KEY = "ac_" + "5a".repeat(20);
const OTHER_KEY = "ac_" + "11".repeat(20);
const MEMORY_KEY = "anona_mem_" + "dd".repeat(20);
const ANONA_KEY_VARS = ["ANONA_API_KEY", "ANONA_COMPUTE_API_KEY"] as const;
const HOST_VARS = ["E2B_DOMAIN", "E2B_API_URL"] as const;

let saved: Record<string, string | undefined> = {};
let emit: ReturnType<typeof vi.spyOn>;
let rec: KeyRecorder;

// Every TCP connection the test process opens is checked: only loopback (the
// listener, also as the proxy that *.invalid and default hosts are sent
// through) may be reached. Anything else is a real host, and fails the test.
let stray: string[] = [];
dc.subscribe("net.client.socket", (m) => {
  const socket = (m as { socket: Socket }).socket;
  socket.once("connect", () => {
    const addr = socket.remoteAddress ?? "";
    if (addr !== "127.0.0.1" && addr !== "::1" && addr !== "::ffff:127.0.0.1") stray.push(addr);
  });
});

beforeEach(async () => {
  saved = Object.fromEntries(VARS.map((v) => [v, process.env[v]]));
  for (const v of VARS) delete process.env[v];
  resetEnvWarnings();
  emit = vi.spyOn(process, "emitWarning").mockImplementation(() => {});
  rec = await new KeyRecorder(KEY).start();
  stray = [];
});

afterEach(async () => {
  expect(stray, "a request went to a real host").toEqual([]);
  await rec.stop();
  for (const v of VARS) {
    if (saved[v] === undefined) delete process.env[v];
    else process.env[v] = saved[v];
  }
  emit.mockRestore();
  resetEnvWarnings();
});

/** Point `v` at the listener, as another provider's host. */
function hostEnv(v: string): string {
  return v === "E2B_DOMAIN" ? "e2b.invalid" : rec.url;
}

function shown(v: string): string {
  return v === "E2B_DOMAIN" ? "api.e2b.invalid" : `127.0.0.1:${rec.port}`;
}

/** Run `fn`; the AnonaCredentialError it threw, or undefined after any other outcome. */
async function attempt(fn: () => unknown): Promise<AnonaCredentialError | undefined> {
  try {
    await fn();
  } catch (error) {
    if (error instanceof AnonaCredentialError) return error;
  }
  return undefined;
}

/**
 * The proxy option, for a host given as a domain (https://api.<domain>): the
 * listener then sees the CONNECT. e2b tunnels plain http through a proxy too,
 * so an http API URL goes to the listener directly, where the key can be read.
 */
function via(proxied: boolean): { proxy?: string } {
  return proxied ? { proxy: rec.url } : {};
}

// list and kill take no proxy option, nor do Runners and configure.
const OPS: Record<string, (proxied: boolean) => unknown> = {
  create: (p) => Sandbox.create({ ...via(p), waitForCapacityMs: 0 }),
  connect: (p) => Sandbox.connect("sbx-1", { ...via(p), waitForCapacityMs: 0 }),
  list: () => Sandbox.list().nextItems(),
  kill: () => Sandbox.kill("sbx-1"),
  "runners.listJobs": () => runners.listJobs(),
  "runners.listInstallations": () => runners.listInstallations(),
  configure: () => configure(),
};
const create = (proxied: boolean) => () => (OPS.create as (p: boolean) => unknown)(proxied);

describe("refused: nothing is sent", () => {
  for (const keyVar of ANONA_KEY_VARS) {
    for (const hostVar of HOST_VARS) {
      for (const op of Object.keys(OPS)) {
        it(`${keyVar} + ${hostVar}: ${op}`, async () => {
          process.env[keyVar] = KEY;
          process.env[hostVar] = hostEnv(hostVar);
          // Always through the listener as a proxy: should the guard fail to refuse,
          // even an https request to a default host ends at the listener.
          const err = await attempt(() => (OPS[op] as (p: boolean) => unknown)(true));
          expect(err, `${op}: no refusal`).toBeInstanceOf(AnonaCredentialError);
          expect(err?.message).toContain(`${hostVar} points at ${shown(hostVar)},`);
          expect(err?.message).toContain(`refusing to send ${keyVar} there`);
          expect(err?.message).not.toContain(KEY);
          expect(rec.arrivals).toBe(0);
        });
      }
    }
    it(`${keyVar} + E2B_SANDBOX_URL is refused`, async () => {
      process.env[keyVar] = KEY;
      process.env.E2B_SANDBOX_URL = rec.url;
      const err = await attempt(create(true)); // the API host is the default: keep it at the listener
      expect(err?.message).toContain(`E2B_SANDBOX_URL points at 127.0.0.1:${rec.port},`);
      expect(rec.arrivals).toBe(0);
    });
  }

  it("the message", () => {
    process.env.ANONA_API_KEY = KEY;
    process.env.E2B_DOMAIN = "e2b.invalid";
    expect(() => Sandbox.connectionDefaults()).toThrow(
      "anona-compute: E2B_DOMAIN points at api.e2b.invalid, which may be another provider's host; " +
        "refusing to send ANONA_API_KEY there. To use that host, put its key in E2B_API_KEY and unset ANONA_API_KEY. " +
        "To stay on Anona Compute, unset E2B_DOMAIN, or set ANONA_COMPUTE_DOMAIN to your Anona Compute domain.",
    );
  });

  it("a key configure() copied is still an Anona key", async () => {
    process.env.ANONA_API_KEY = KEY;
    configure();
    expect(process.env.E2B_API_KEY).toBe(KEY);
    process.env.E2B_API_URL = rec.url;
    expect(await attempt(create(true))).toBeInstanceOf(AnonaCredentialError);
    expect(rec.arrivals).toBe(0);
  });

  it("configure() refuses before copying the key", () => {
    process.env.ANONA_COMPUTE_API_KEY = KEY;
    process.env.E2B_DOMAIN = "e2b.invalid";
    expect(() => configure()).toThrow(AnonaCredentialError);
    expect(process.env.E2B_API_KEY).toBeUndefined();
  });
});

describe("allowed: the request goes out", () => {
  it("E2B_API_KEY goes to the E2B host", async () => {
    process.env.E2B_API_KEY = KEY;
    process.env.E2B_API_URL = rec.url;
    expect(await attempt(create(false))).toBeUndefined();
    expect(rec.keyMatched.length).toBeGreaterThan(0);
    expect(rec.keyMatched.every(Boolean)).toBe(true);
  });

  it("E2B_API_KEY with E2B_DOMAIN is not refused", async () => {
    process.env.E2B_API_KEY = KEY;
    process.env.E2B_DOMAIN = "e2b.invalid";
    expect(await attempt(create(true))).toBeUndefined();
    expect(rec.connects.length).toBeGreaterThan(0);
    expect(new Set(rec.connects)).toEqual(new Set(["api.e2b.invalid:443"]));
  });

  // Since 0.6.0 ANONA_API_KEY beats E2B_API_KEY, so a setup that kept both for two
  // providers now resolves to the Anona key - and is refused, not sent.
  it("an Anona key beside E2B_API_KEY is used, and refused for an E2B_API_URL host", async () => {
    process.env.E2B_API_KEY = OTHER_KEY;
    process.env.ANONA_API_KEY = KEY;
    process.env.E2B_API_URL = rec.url;
    const err = await attempt(create(false));
    expect(err).toBeInstanceOf(AnonaCredentialError);
    expect(String(err)).toMatch(/E2B_API_URL .*ANONA_API_KEY/);
    expect(rec.keyMatched.some(Boolean)).toBe(false);
  });

  for (const hostVar of HOST_VARS) {
    it(`a key passed in code goes anywhere (${hostVar})`, async () => {
      process.env.ANONA_API_KEY = OTHER_KEY;
      process.env[hostVar] = hostEnv(hostVar);
      expect(await attempt(() => Sandbox.create({ apiKey: KEY, ...via(hostVar === "E2B_DOMAIN"), waitForCapacityMs: 0 }))).toBeUndefined();
      if (hostVar === "E2B_API_URL") {
        expect(rec.keyMatched.length).toBeGreaterThan(0);
        expect(rec.keyMatched.every(Boolean)).toBe(true);
      } else {
        expect(new Set(rec.connects)).toEqual(new Set(["api.e2b.invalid:443"]));
      }
    });
  }

  it("a key passed to configure() goes anywhere", async () => {
    process.env.E2B_API_URL = rec.url;
    configure({ apiKey: KEY });
    expect(await attempt(create(false))).toBeUndefined();
    expect(rec.keyMatched.length).toBeGreaterThan(0);
    expect(rec.keyMatched.every(Boolean)).toBe(true);
  });

  for (const keyVar of ANONA_KEY_VARS) {
    it(`${keyVar} goes to an ANONA_API_URL host`, async () => {
      process.env[keyVar] = KEY;
      process.env.ANONA_API_URL = rec.url;
      expect(await attempt(create(false))).toBeUndefined();
      expect(rec.keyMatched.length).toBeGreaterThan(0);
      expect(rec.keyMatched.every(Boolean)).toBe(true);
    });
  }

  it("ANONA_API_KEY goes to an ANONA_DOMAIN host", async () => {
    process.env.ANONA_API_KEY = KEY;
    process.env.ANONA_DOMAIN = "anona.invalid";
    expect(await attempt(create(true))).toBeUndefined();
    expect(new Set(rec.connects)).toEqual(new Set(["api.anona.invalid:443"]));
  });

  it("an explicit domain beats E2B_DOMAIN", async () => {
    process.env.ANONA_API_KEY = KEY;
    process.env.E2B_DOMAIN = "elsewhere.invalid";
    expect(
      await attempt(() => Sandbox.create({ domain: "anona.invalid", proxy: rec.url, waitForCapacityMs: 0 })),
    ).toBeUndefined();
    expect(new Set(rec.connects)).toEqual(new Set(["api.anona.invalid:443"]));
  });

  it("a memory key in ANONA_API_KEY is not an Anona Compute key", () => {
    process.env.ANONA_API_KEY = MEMORY_KEY;
    process.env.E2B_DOMAIN = "e2b.invalid";
    expect(credentialRefusal()).toBeUndefined();
  });
});

describe("resolve only: the real Anona host is never contacted", () => {
  const refusal = (env: Record<string, string>) => credentialRefusal({ ANONA_API_KEY: KEY, ...env });

  const allowed: [string, string][] = [
    ["E2B_DOMAIN", "compute.anonalabs.com"],
    ["E2B_DOMAIN", "Compute.AnonaLabs.COM"],
    ["E2B_DOMAIN", "compute.anonalabs.com."],
    ["E2B_DOMAIN", "  compute.anonalabs.com \n"],
    ["E2B_API_URL", "https://api.compute.anonalabs.com"],
    ["E2B_API_URL", "https://api.compute.anonalabs.com/"],
    ["E2B_API_URL", "HTTPS://API.Compute.AnonaLabs.com.//"],
    ["E2B_API_URL", "https://api.compute.anonalabs.com:443"],
    ["E2B_API_URL", " https://api.compute.anonalabs.com "],
    ["E2B_API_URL", "https://compute.anonalabs.com"],
  ];
  for (const [v, value] of allowed) {
    it(`allows ${v}=${JSON.stringify(value)}`, () => expect(refusal({ [v]: value })).toBeUndefined());
  }

  it("allows the Anona host through the Sandbox class", () => {
    process.env.ANONA_COMPUTE_API_KEY = KEY;
    process.env.E2B_DOMAIN = "compute.anonalabs.com";
    expect(() => Sandbox.connectionDefaults()).not.toThrow();
  });

  const refused: [string, string][] = [
    ["E2B_DOMAIN", "e2b.invalid"],
    ["E2B_DOMAIN", "compute.anonalabs.com.e2b.invalid"],
    ["E2B_DOMAIN", "e2b.invalid/compute.anonalabs.com"],
    ["E2B_DOMAIN", "compute.anonalabs.com@e2b.invalid"],
    ["E2B_DOMAIN", "compute.anonalabs.com:8443"],
    ["E2B_DOMAIN", "api.compute.anonalabs.com"],
    ["E2B_DOMAIN", "xcompute.anonalabs.com"],
    ["E2B_API_URL", "https://api.compute.anonalabs.com.e2b.invalid"],
    ["E2B_API_URL", "https://api.compute.anonalabs.com@e2b.invalid"],
    ["E2B_API_URL", "https://user:pw@api.compute.anonalabs.com"],
    ["E2B_API_URL", "https://api.compute.anonalabs.com:8443"],
    ["E2B_API_URL", "http://api.compute.anonalabs.com"],
    ["E2B_API_URL", "https://e2b.invalid/api.compute.anonalabs.com"],
    ["E2B_API_URL", "https://api.compute.anonalabs.com:notaport"],
    ["E2B_SANDBOX_URL", "https://sandbox.e2b.invalid"],
  ];
  for (const [v, value] of refused) {
    it(`refuses ${v}=${JSON.stringify(value)}`, () => {
      const msg = refusal({ [v]: value });
      expect(msg).toBeDefined();
      expect(msg?.startsWith(`anona-compute: ${v} `)).toBe(true);
      expect(msg).not.toContain("pw");
      expect(msg).not.toContain("user");
    });
  }

  for (const keyVar of ANONA_KEY_VARS) {
    it(`guards ${keyVar}`, () => {
      const msg = credentialRefusal({ [keyVar]: KEY, E2B_API_URL: "https://api.e2b.invalid" });
      expect(msg).toContain(`refusing to send ${keyVar} there`);
    });
  }

  it("allows an ANONA_* host even beside E2B_* variables", () => {
    expect(refusal({ ANONA_DOMAIN: "anona.invalid" })).toBeUndefined();
    expect(refusal({ ANONA_API_URL: "https://api.anona.invalid", E2B_DOMAIN: "e2b.invalid" })).toBeUndefined();
    expect(refusal({ E2B_DOMAIN: "X.invalid.", ANONA_DOMAIN: "x.invalid" })).toBeUndefined();
    expect(refusal({ ANONA_API_URL: "http://127.0.0.1:9", E2B_API_URL: " HTTP://127.0.0.1:9// " })).toBeUndefined();
  });

  it("allows options beside E2B_* variables", () => {
    const env = { ANONA_API_KEY: KEY, E2B_DOMAIN: "e2b.invalid", E2B_SANDBOX_URL: "https://s.e2b.invalid" };
    expect(credentialRefusal(env, { apiKey: KEY })).toBeUndefined();
    const noSandbox = { ANONA_API_KEY: KEY, E2B_DOMAIN: "e2b.invalid" };
    expect(credentialRefusal(noSandbox, { domain: "anona.invalid" })).toBeUndefined();
    expect(credentialRefusal(noSandbox, { apiUrl: "https://api.anona.invalid" })).toBeUndefined();
  });
});

describe("E2B_DEBUG chooses a host too (http://localhost:3000)", () => {
  for (const keyVar of ANONA_KEY_VARS) {
    it(`refuses ${keyVar} + E2B_DEBUG=true`, async () => {
      process.env[keyVar] = KEY;
      process.env.E2B_DEBUG = "true";
      expect(() => Sandbox.connectionDefaults()).toThrow(
        `anona-compute: E2B_DEBUG points at localhost:3000, which may be another provider's host; ` +
          `refusing to send ${keyVar} there.`,
      );
      expect(() => Sandbox.connectionDefaults({ domain: "anona.invalid" })).toThrow(AnonaCredentialError);
      expect(await attempt(() => runners.listJobs())).toBeInstanceOf(AnonaCredentialError);
      expect(rec.arrivals).toBe(0);
    });
  }

  it("allows it with E2B_API_KEY, a key or debug option, an apiUrl option, or when off", () => {
    expect(credentialRefusal({ E2B_DEBUG: "TRUE", E2B_API_KEY: KEY })).toBeUndefined();
    const env = { E2B_DEBUG: "true", ANONA_API_KEY: KEY };
    expect(credentialRefusal(env, { apiKey: KEY })).toBeUndefined();
    expect(credentialRefusal(env, { debug: true })).toBeUndefined();
    expect(credentialRefusal(env, { apiUrl: "http://127.0.0.1:9" })).toBeUndefined();
    expect(credentialRefusal({ E2B_DEBUG: "false", ANONA_API_KEY: KEY })).toBeUndefined();
  });

  it("treats configure({ debug }) as an option", () => {
    process.env.ANONA_API_KEY = KEY;
    configure({ debug: true });
    expect(credentialRefusal()).toBeUndefined();
  });
});

// applyEnv copies an Anona key into E2B_API_KEY for the stock E2B SDK, so it
// refuses before copying when an E2B_* variable alone chose another host.
describe("applyEnv guard", () => {
  it("refuses and copies nothing for an E2B_DOMAIN-only host", () => {
    const e: Record<string, string | undefined> = { ANONA_API_KEY: "ac_" + "0".repeat(40), E2B_DOMAIN: "leak.invalid" };
    expect(() => applyEnv(e)).toThrow(AnonaCredentialError);
    expect(e.E2B_API_KEY).toBeUndefined();
  });
  it("still copies for the public host", () => {
    const e: Record<string, string | undefined> = { ANONA_API_KEY: "ac_" + "0".repeat(40), E2B_DOMAIN: "compute.anonalabs.com" };
    applyEnv(e);
    expect(e.E2B_API_KEY).toBe("ac_" + "0".repeat(40));
  });
});

// The advice in a refusal really resolves it.
describe("refusal advice", () => {
  const FIXES = [
    ["E2B_DOMAIN", "e2b.invalid", "ANONA_COMPUTE_DOMAIN", "compute.anonalabs.com"],
    ["E2B_API_URL", "https://api.e2b.invalid", "ANONA_COMPUTE_API_URL", "https://api.compute.anonalabs.com"],
    ["E2B_DEBUG", "true", "ANONA_COMPUTE_API_URL", "https://api.compute.anonalabs.com"],
  ] as const;
  for (const [v, value, fix, fixValue] of FIXES) {
    it(`${v}: the stay-on-Anona advice resolves the refusal`, () => {
      const env: Record<string, string> = { ANONA_API_KEY: KEY, [v]: value };
      const msg = credentialRefusal(env);
      expect(msg).toContain(`set ${fix} to your Anona Compute`);
      if (v !== "E2B_DOMAIN") {
        // ANONA_COMPUTE_DOMAIN would not help against an API URL variable, so it is not offered.
        expect(msg).not.toContain("ANONA_COMPUTE_DOMAIN");
        expect(credentialRefusal({ ...env, ANONA_COMPUTE_DOMAIN: "compute.anonalabs.com" })).toBeDefined();
      }
      expect(credentialRefusal({ ...env, [fix]: fixValue })).toBeUndefined();
      expect(credentialRefusal({ ANONA_API_KEY: KEY })).toBeUndefined();
    });
  }

  it("E2B_SANDBOX_URL: the only advice is to unset it", () => {
    const msg = credentialRefusal({ ANONA_API_KEY: KEY, E2B_SANDBOX_URL: "https://sbx.e2b.invalid" });
    expect(msg?.endsWith("To stay on Anona Compute, unset E2B_SANDBOX_URL.")).toBe(true);
  });

  it("the use-that-host advice names every Anona key", () => {
    // Unsetting only ANONA_COMPUTE_API_KEY would promote ANONA_API_KEY, refused again.
    const env = { ANONA_COMPUTE_API_KEY: KEY, ANONA_API_KEY: OTHER_KEY, E2B_API_URL: "https://api.e2b.invalid" };
    const msg = credentialRefusal(env);
    expect(msg).toContain("refusing to send ANONA_COMPUTE_API_KEY there");
    expect(msg).toContain("put its key in E2B_API_KEY and unset ANONA_COMPUTE_API_KEY and ANONA_API_KEY.");
    expect(credentialRefusal({ ...env, ANONA_COMPUTE_API_KEY: "" })).toBeDefined(); // half the advice
    expect(credentialRefusal({ E2B_API_KEY: "e2b_" + "88".repeat(20), E2B_API_URL: "https://api.e2b.invalid" })).toBeUndefined();
  });
});

// The mirror: an E2B key is not sent to an Anona host while E2B_* points elsewhere.
describe("E2B_API_KEY to an Anona host", () => {
  const E2B_KEY = "e2b_" + "3c".repeat(20);
  const REFUSED: [Record<string, string>, Record<string, string>][] = [
    [{ ANONA_DOMAIN: "anona.invalid" }, { E2B_DOMAIN: "e2b.invalid" }],
    [{ ANONA_DOMAIN: "compute.anonalabs.com" }, { E2B_DOMAIN: "e2b.invalid" }],
    [{ ANONA_API_URL: "https://api.anona.invalid" }, { E2B_API_URL: "https://api.e2b.invalid" }],
    [{ ANONA_COMPUTE_API_URL: "https://api.compute.anonalabs.com" }, { E2B_DOMAIN: "e2b.invalid" }],
    [{ ANONA_DOMAIN: "anona.invalid" }, { E2B_SANDBOX_URL: "https://sbx.e2b.invalid" }],
  ];
  for (const [anona, e2b] of REFUSED) {
    const v = Object.keys(e2b)[0] as string;
    const decider = Object.keys(anona)[0] as string;
    it(`refuses ${decider} + ${v}`, async () => {
      Object.assign(process.env, { E2B_API_KEY: E2B_KEY, ...anona, ...e2b });
      const msg = credentialRefusal();
      expect(msg?.startsWith(`anona-compute: ${v} `)).toBe(true);
      expect(msg).toContain("E2B_API_KEY looks like that provider's key");
      expect(msg).toContain(`that ${decider} chose`);
      expect(msg).not.toContain(E2B_KEY);
      expect(() => Sandbox.connectionDefaults()).toThrow(AnonaCredentialError);
      expect(await attempt(() => runners.listJobs())).toBeInstanceOf(AnonaCredentialError);
      const e2bVars = () => Object.entries(process.env).filter(([k]) => k.startsWith("E2B_"));
      const before = e2bVars();
      expect(() => configure()).toThrow(AnonaCredentialError);
      expect(e2bVars()).toEqual(before);
    });
  }

  it("sends nothing", async () => {
    process.env.E2B_API_KEY = KEY;
    process.env.ANONA_API_URL = rec.url; // the "Anona" host, a listener here
    process.env.E2B_DOMAIN = "e2b.invalid";
    const err = await attempt(() => Sandbox.create({ waitForCapacityMs: 0 }));
    expect(err).toBeInstanceOf(AnonaCredentialError);
    expect(rec.arrivals).toBe(0);
  });

  const ALLOWED: Record<string, string>[] = [
    { ANONA_DOMAIN: "anona.invalid" },
    { ANONA_DOMAIN: "anona.invalid", E2B_DOMAIN: "compute.anonalabs.com" },
    { ANONA_DOMAIN: "anona.invalid", E2B_DOMAIN: "ANONA.invalid." },
    { ANONA_API_URL: "https://api.anona.invalid", E2B_API_URL: "https://API.anona.invalid:443/" },
    { ANONA_DOMAIN: "anona.invalid", E2B_SANDBOX_URL: "https://compute.anonalabs.com/" },
    { ANONA_DOMAIN: "anona.invalid", E2B_DOMAIN: "   " },
    { E2B_DOMAIN: "e2b.invalid" },
  ];
  for (const env of ALLOWED) {
    it(`allows ${JSON.stringify(env)}`, () => {
      expect(credentialRefusal({ E2B_API_KEY: E2B_KEY, ...env })).toBeUndefined();
    });
  }

  it("does not cover hosts chosen in code", () => {
    const env = { E2B_API_KEY: E2B_KEY, E2B_DOMAIN: "e2b.invalid" };
    expect(credentialRefusal(env, { domain: "anona.invalid" })).toBeUndefined();
    expect(credentialRefusal(env, { apiUrl: "https://api.anona.invalid" })).toBeUndefined();
    Object.assign(process.env, env);
    configure({ domain: "anona.invalid" });
    expect(credentialRefusal()).toBeUndefined();
  });
});

// configure() with both key families.
describe("configure() with an Anona key and E2B_API_KEY", () => {
  const E2B_KEY = "e2b_" + "3c".repeat(20);

  it("refuses when they differ, and changes nothing", () => {
    process.env.ANONA_API_KEY = KEY;
    process.env.E2B_API_KEY = E2B_KEY;
    const e2bVars = () => Object.entries(process.env).filter(([k]) => k.startsWith("E2B_"));
    const before = e2bVars();
    let err: unknown;
    try {
      configure();
    } catch (x) {
      err = x;
    }
    expect(err).toBeInstanceOf(AnonaCredentialError);
    expect((err as Error).message).toBe(
      "anona-compute: ANONA_API_KEY and E2B_API_KEY are both set with different values. configure() copies " +
        "one key into E2B_API_KEY for the stock E2B SDK, in this process and every child process, so it will " +
        "not choose between them. Unset E2B_API_KEY to use ANONA_API_KEY, unset ANONA_API_KEY to use " +
        "E2B_API_KEY, or pass apiKey to configure().",
    );
    expect(e2bVars()).toEqual(before);
  });

  it("allows the same key in both", () => {
    process.env.ANONA_COMPUTE_API_KEY = KEY;
    process.env.E2B_API_KEY = KEY;
    configure();
    expect(process.env.E2B_API_KEY).toBe(KEY);
  });

  it("allows it when the winning key matches E2B_API_KEY", () => {
    process.env.ANONA_COMPUTE_API_KEY = KEY;
    process.env.E2B_API_KEY = KEY;
    process.env.ANONA_API_KEY = "ac_" + "4d".repeat(20);
    configure();
    expect(process.env.E2B_API_KEY).toBe(KEY);
  });

  it("names the winning key", () => {
    process.env.ANONA_COMPUTE_API_KEY = KEY;
    process.env.E2B_API_KEY = E2B_KEY;
    process.env.ANONA_API_KEY = E2B_KEY;
    expect(() => configure()).toThrow(
      /^anona-compute: ANONA_COMPUTE_API_KEY and E2B_API_KEY are both set.*Unset E2B_API_KEY to use ANONA_COMPUTE_API_KEY, unset ANONA_COMPUTE_API_KEY to use E2B_API_KEY/,
    );
  });

  const ONE: [Record<string, string>, string][] = [
    [{ ANONA_API_KEY: KEY }, KEY],
    [{ E2B_API_KEY: E2B_KEY }, E2B_KEY],
    [{ ANONA_API_KEY: MEMORY_KEY, E2B_API_KEY: E2B_KEY }, E2B_KEY],
    [{ ANONA_COMPUTE_API_KEY: "   ", E2B_API_KEY: E2B_KEY }, E2B_KEY],
  ];
  for (const [env, want] of ONE) {
    it(`is unchanged with one key: ${Object.keys(env).join(" + ")}`, () => {
      Object.assign(process.env, env);
      configure();
      expect(process.env.E2B_API_KEY).toBe(want);
    });
  }

  it("is not a mixed setup when apiKey is passed", () => {
    process.env.ANONA_API_KEY = KEY;
    process.env.E2B_API_KEY = E2B_KEY;
    configure({ apiKey: KEY });
    expect(process.env.E2B_API_KEY).toBe(KEY);
    configure(); // E2B_API_KEY now holds configure()'s own value
  });
});
