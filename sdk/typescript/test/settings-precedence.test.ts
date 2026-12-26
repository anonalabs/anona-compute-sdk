// The TypeScript SDK, its Runners and configure() against the shared case table.
//
// sdk/testdata/settings-precedence.json is generated from the rules in
// sdk/testdata/gen_settings_precedence.py, not from this SDK's code, and the
// Python SDK runs the same cases (tests/test_settings_precedence.py), so the two
// cannot drift apart. Every case also checks the credential rule: a key from an
// ANONA_* variable never goes to a host that only an E2B_* variable chose.
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import { ConnectionConfig } from "e2b";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { AnonaCredentialError, Sandbox, configure } from "../src/index.js";
import { credentialRefusal, resetEnvWarnings, resolveSetting, resolvedApiUrl } from "../src/config.js";
import { config as runnersConfig } from "../src/runners.js";

interface Case {
  name: string;
  env: Record<string, string>;
  args: { api_key?: string; api_url?: string; domain?: string };
  expect: {
    api_key_from: string | null;
    api_url: string;
    api_url_from: string;
    refused: string | null;
    configure_refused: boolean;
  };
}

const here = dirname(fileURLToPath(import.meta.url));
const CASES: Case[] = JSON.parse(readFileSync(join(here, "../../testdata/settings-precedence.json"), "utf8")).cases;

const VARS = [
  "E2B_API_KEY", "E2B_DOMAIN", "E2B_API_URL", "E2B_DEBUG", "E2B_SANDBOX_URL",
  "ANONA_API_KEY", "ANONA_DOMAIN", "ANONA_API_URL",
  "ANONA_COMPUTE_API_KEY", "ANONA_COMPUTE_DOMAIN", "ANONA_COMPUTE_API_URL",
];
let saved: Record<string, string | undefined> = {};
let savedEmit: typeof process.emitWarning;

beforeEach(() => {
  saved = Object.fromEntries(VARS.map((v) => [v, process.env[v]]));
  for (const v of VARS) delete process.env[v];
  resetEnvWarnings();
  savedEmit = process.emitWarning;
  process.emitWarning = () => {};
});
afterEach(() => {
  for (const v of VARS) {
    if (saved[v] === undefined) delete process.env[v];
    else process.env[v] = saved[v];
  }
  resetEnvWarnings();
  process.emitWarning = savedEmit;
});

const opts = (c: Case) => ({
  ...(c.args.api_key ? { apiKey: c.args.api_key } : {}),
  ...(c.args.api_url ? { apiUrl: c.args.api_url } : {}),
  ...(c.args.domain ? { domain: c.args.domain } : {}),
});
// The table says "argument" where this SDK says "option".
const from = (s: string | null) => (s === "argument" ? "option" : (s ?? undefined));
const expectedKey = (c: Case) =>
  c.expect.api_key_from === null ? undefined : c.expect.api_key_from === "argument" ? c.args.api_key : c.env[c.expect.api_key_from];
const setEnv = (c: Case) => Object.assign(process.env, c.env);

describe("shared settings table: Sandbox", () => {
  it.each(CASES.map((c) => [c.name, c] as const))("%s", (_, c) => {
    setEnv(c);
    const o = opts(c);
    const refusal = credentialRefusal(process.env, o);
    if (c.expect.refused) {
      expect(refusal).toMatch(new RegExp(`^anona-compute: ${c.expect.refused} `));
      expect(() => Sandbox.connectionDefaults(o)).toThrow(AnonaCredentialError);
      return;
    }
    expect(refusal).toBeUndefined();
    expect(resolveSetting("apiKey", o)[1]).toBe(from(c.expect.api_key_from));
    expect(resolvedApiUrl(process.env, o)).toEqual([c.expect.api_url, from(c.expect.api_url_from)]);
    const cfg = new ConnectionConfig(Sandbox.connectionDefaults(o));
    expect(cfg.apiKey).toBe(expectedKey(c));
    expect(cfg.apiUrl).toBe(c.expect.api_url);
  });
});

const envOnly = CASES.filter((c) => Object.keys(c.args).length === 0);

describe("shared settings table: Runners", () => {
  it.each(envOnly.map((c) => [c.name, c] as const))("%s", (_, c) => {
    setEnv(c);
    if (c.expect.refused) {
      expect(() => runnersConfig()).toThrow(AnonaCredentialError);
      return;
    }
    const cfg = runnersConfig();
    expect(cfg.apiKey).toBe(expectedKey(c));
    expect(cfg.apiUrl).toBe(c.expect.api_url);
    // Runners never writes the key where a stock e2b call would pick it up.
    expect(process.env.E2B_API_KEY).toBe(c.env.E2B_API_KEY);
  });
});

describe("shared settings table: configure() then the stock SDK", () => {
  it.each(envOnly.map((c) => [c.name, c] as const))("%s", (_, c) => {
    setEnv(c);
    if (c.expect.configure_refused) {
      const e2b = () => Object.entries(process.env).filter(([k]) => k.startsWith("E2B_"));
      const before = e2b();
      expect(() => configure()).toThrow(AnonaCredentialError);
      expect(e2b()).toEqual(before); // refused before anything was written
      return;
    }
    configure();
    const cfg = new ConnectionConfig();
    expect(cfg.apiKey).toBe(expectedKey(c));
    expect(cfg.apiUrl).toBe(c.expect.api_url);
  });
});
