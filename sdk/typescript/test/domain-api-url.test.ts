// An explicit `domain` option beats an API URL in the environment.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { resetEnvWarnings } from "../src/config.js";
import { ConnectionConfig } from "e2b";

import { Sandbox, configure } from "../src/index.js";

const VARS = [
  "E2B_API_KEY",
  "E2B_DOMAIN",
  "E2B_API_URL",
  "E2B_DEBUG",
  "ANONA_API_KEY",
  "ANONA_DOMAIN",
  "ANONA_API_URL",
  "ANONA_COMPUTE_API_KEY",
  "ANONA_COMPUTE_DOMAIN",
  "ANONA_COMPUTE_API_URL",
];
const URL_VARS = ["E2B_API_URL", "ANONA_API_URL", "ANONA_COMPUTE_API_URL"] as const;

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

describe("explicit domain against an env API URL", () => {
  for (const v of URL_VARS) {
    it(`a domain option beats ${v}`, () => {
      process.env[v] = "https://api.env.test";
      const cfg = new ConnectionConfig(Sandbox.connectionDefaults({ domain: "arg.test" }));
      expect(cfg.domain).toBe("arg.test");
      expect(cfg.apiUrl).toBe("https://api.arg.test");
    });

    it(`configure({ domain }) beats ${v}`, () => {
      process.env[v] = "https://api.env.test";
      configure({ domain: "arg.test" });
      // The stock e2b SDK, reading only the environment, and the Anona Sandbox agree.
      expect(new ConnectionConfig().apiUrl).toBe("https://api.arg.test");
      expect(new ConnectionConfig(Sandbox.connectionDefaults()).apiUrl).toBe("https://api.arg.test");
    });
  }

  it("an apiUrl option still beats a domain option", () => {
    process.env.ANONA_API_URL = "https://api.env.test";
    const cfg = new ConnectionConfig(Sandbox.connectionDefaults({ domain: "arg.test", apiUrl: "https://direct.test" }));
    expect(cfg.apiUrl).toBe("https://direct.test");
  });

  it("without a domain option the env API URL still counts", () => {
    process.env.ANONA_COMPUTE_API_URL = "https://api.env.test";
    expect(new ConnectionConfig(Sandbox.connectionDefaults()).apiUrl).toBe("https://api.env.test");
  });

  // e2b's create resolves the caller's options, then passes the result back
  // through resolveOpts (createSandbox). The domain the defaults filled in on the
  // first pass must not then count as a domain option and override E2B_API_URL.
  it("E2B_API_URL survives e2b resolving the options twice", () => {
    process.env.E2B_API_URL = "https://api.env.test";
    const once = Sandbox.connectionDefaults({});
    const twice = Sandbox.connectionDefaults(once);
    expect(new ConnectionConfig(twice).apiUrl).toBe("https://api.env.test");
    expect(new ConnectionConfig(Sandbox.connectionDefaults({ ...once })).apiUrl).toBe("https://api.env.test");
  });

  it("a domain option still wins after a second resolution", () => {
    process.env.E2B_API_URL = "https://api.env.test";
    const twice = Sandbox.connectionDefaults(Sandbox.connectionDefaults({ domain: "arg.test" }));
    expect(new ConnectionConfig(twice).apiUrl).toBe("https://api.arg.test");
  });

  it("keeps E2B's local URL in debug mode", () => {
    const cfg = new ConnectionConfig(Sandbox.connectionDefaults({ domain: "arg.test", debug: true }));
    expect(cfg.apiUrl).toBe("http://localhost:3000");
  });

  it("does not warn about API URL variables a domain option overrides", () => {
    process.env.ANONA_API_URL = "https://api.a.test";
    process.env.ANONA_COMPUTE_API_URL = "https://api.b.test";
    Sandbox.connectionDefaults({ domain: "arg.test" });
    expect(emit).not.toHaveBeenCalled();
  });
});
