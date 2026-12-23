import { ConnectionConfig, InvalidArgumentError, NotFoundError } from "e2b";
import { describe, expect, it, vi } from "vitest";

import { askForHelp } from "../src/index.js";
import { Help, pollTimeoutMs, sandboxCredentials } from "../src/help.js";

const ENV = { ANONA_HELP_URL: "https://api.example.test", ANONA_HELP_TOKEN: "tok", ANONA_SANDBOX_ID: "sbx_1" };
const NOFILES = { help: "/nonexistent/help.env", sandboxId: "/nonexistent/sandbox-id" };

const req = (status: string) => ({
  id: "r1",
  sandboxId: "sbx_1",
  reason: "login needed",
  message: "m",
  status,
  expiresAt: "2026-12-07T10:00:00Z",
});

function scripted(statuses: string[]) {
  const seen: { method: string; url: string; headers: Record<string, string>; body: unknown }[] = [];
  const fetchFn = (async (url: string, init: RequestInit) => {
    seen.push({
      method: init.method ?? "GET",
      url,
      headers: init.headers as Record<string, string>,
      body: init.body ? JSON.parse(init.body as string) : undefined,
    });
    const status = statuses.shift() ?? "open";
    return new Response(JSON.stringify(req(status)), { status: init.method === "POST" ? 201 : 200 });
  }) as unknown as typeof fetch;
  return { seen, fetchFn };
}

describe("askForHelp from inside a sandbox", () => {
  it("raises, long-polls and returns done, using only the sandbox token", async () => {
    const { seen, fetchFn } = scripted(["open", "open", "done"]);
    const r = await askForHelp({ reason: "login needed", message: "portal", env: ENV, files: NOFILES, fetch: fetchFn });
    expect(r.status).toBe("done");
    expect(seen.map((s) => s.method)).toEqual(["POST", "GET", "GET"]);
    expect(seen[0]!.url).toBe("https://api.example.test/v1/sandbox-help/requests");
    expect(seen[0]!.body).toEqual({ reason: "login needed", timeoutSeconds: 900, message: "portal" });
    expect(seen[1]!.url).toMatch(/\/v1\/sandbox-help\/requests\/r1\?wait=\d+$/);
    for (const s of seen) {
      expect(s.headers["X-Anona-Help-Token"]).toBe("tok");
      expect(s.headers["X-Anona-Sandbox"]).toBe("sbx_1");
      expect(s.headers["X-API-Key"]).toBeUndefined();
    }
  });

  it("returns the open request when asked not to wait", async () => {
    const { seen, fetchFn } = scripted(["open"]);
    const r = await askForHelp({ reason: "mfa", wait: false, env: ENV, files: NOFILES, fetch: fetchFn });
    expect(r.status).toBe("open");
    expect(seen).toHaveLength(1);
  });

  it("reports a server-side timeout", async () => {
    const { fetchFn } = scripted(["open", "timed_out"]);
    const r = await askForHelp({ reason: "mfa", env: ENV, files: NOFILES, fetch: fetchFn });
    expect(r.status).toBe("timed_out");
  });

  it("stops polling at its own deadline", async () => {
    const { seen, fetchFn } = scripted(Array(10).fill("open"));
    let t = 0;
    const r = await askForHelp({
      reason: "mfa",
      timeoutSeconds: 600,
      env: ENV,
      files: NOFILES,
      fetch: fetchFn,
      now: () => (t += 400_000),
    });
    expect(r.status).toBe("open");
    expect(seen).toHaveLength(2);
  });

  it("reads no environment, and does not throw, without a process global", () => {
    vi.stubGlobal("process", undefined);
    try {
      expect(sandboxCredentials(undefined, NOFILES)).toBeUndefined();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("works without a sandbox ID and then sends no sandbox header", async () => {
    const env = { ANONA_HELP_URL: "https://api.example.test", ANONA_HELP_TOKEN: "row.mac" };
    expect(sandboxCredentials(env, NOFILES)).toEqual({ url: "https://api.example.test", token: "row.mac", sandboxId: "" });
    const { seen, fetchFn } = scripted(["open", "done"]);
    const r = await askForHelp({ reason: "login needed", env, files: NOFILES, fetch: fetchFn });
    expect(r.status).toBe("done");
    for (const s of seen) {
      expect(s.headers["X-Anona-Help-Token"]).toBe("row.mac");
      expect(s.headers["X-Anona-Sandbox"]).toBeUndefined();
    }
  });

  it("is NotFound when the sandbox has no help credentials", async () => {
    await expect(askForHelp({ reason: "x", env: {}, files: NOFILES })).rejects.toBeInstanceOf(NotFoundError);
  });

  it("maps an API error to the SDK's error types", async () => {
    const fetchFn = (async () => new Response(JSON.stringify({ message: "route not found" }), { status: 404 })) as unknown as typeof fetch;
    await expect(askForHelp({ reason: "x", env: ENV, files: NOFILES, fetch: fetchFn })).rejects.toBeInstanceOf(NotFoundError);
  });

  it("refuses bad arguments before any request", async () => {
    const fetchFn = (() => {
      throw new Error("no request for a bad call");
    }) as unknown as typeof fetch;
    for (const o of [{ reason: "" }, { reason: "x".repeat(121) }, { reason: "x", timeoutSeconds: 5 }, { reason: "x", message: "y".repeat(2001) }]) {
      await expect(askForHelp({ ...o, env: ENV, files: NOFILES, fetch: fetchFn })).rejects.toBeInstanceOf(InvalidArgumentError);
    }
  });

  it("counts reason characters as the gateway does: trimmed, by code point, at most 120", async () => {
    let calls = 0;
    const fetchFn = (async () => {
      calls++;
      return new Response(JSON.stringify(req("open")), { status: 201 });
    }) as unknown as typeof fetch;
    await askForHelp({ reason: `  ${"\u{1F600}".repeat(120)}  `, wait: false, env: ENV, files: NOFILES, fetch: fetchFn });
    expect(calls).toBe(1);
  });

  it("finds the credentials in the help file the platform writes", () => {
    expect(sandboxCredentials({ ANONA_SANDBOX_ID: "sbx_2" }, { help: new URL("./help.env.fixture", import.meta.url).pathname, sandboxId: NOFILES.sandboxId })).toEqual({
      url: "https://h.example.test",
      token: "ft",
      sandboxId: "sbx_2",
    });
  });
});

describe("HelpRequest gateway fields", () => {
  it("reads createdAt and sandboxName, and keeps liveViewUrl out of logs", async () => {
    const full = { ...req("open"), createdAt: "2026-12-07T09:00:00Z", sandboxName: "demo", liveViewUrl: "https://x.test/live#t=secret" };
    const fetchFn = (async () => new Response(JSON.stringify(full), { status: 201 })) as unknown as typeof fetch;
    const r = await askForHelp({ reason: "login needed", wait: false, env: ENV, files: NOFILES, fetch: fetchFn });
    expect(r.createdAt).toBe("2026-12-07T09:00:00Z");
    expect(r.sandboxName).toBe("demo");
    expect(r.liveViewUrl).toBe("https://x.test/live#t=secret");
    expect(JSON.stringify(r)).not.toContain("secret");
    expect(Object.keys(r)).not.toContain("liveViewUrl");
  });
});

describe("long-poll timeout", () => {
  const cfg = (requestTimeoutMs: number) => ({ requestTimeoutMs }) as unknown as ConnectionConfig;

  it("outlasts a short client timeout", () => {
    expect(pollTimeoutMs(cfg(3000), 45)).toBeGreaterThanOrEqual(65_000);
  });

  it("is never shorter than the client's own timeout, and leaves plain reads alone", () => {
    expect(pollTimeoutMs(cfg(300_000), 45)).toBe(300_000);
    expect(pollTimeoutMs(cfg(3000), 0)).toBeUndefined();
  });

  it("is applied to the request Help.get sends", async () => {
    const spy = vi.spyOn(AbortSignal, "timeout");
    const fetchFn = vi.fn(async () => new Response(JSON.stringify(req("open")), { status: 200 }));
    vi.stubGlobal("fetch", fetchFn);
    try {
      const help = new Help("sbx_1", new ConnectionConfig({ apiKey: "k", apiUrl: "https://api.example.test", requestTimeoutMs: 3000 } as never));
      await help.get("r1", 45);
      expect(spy).toHaveBeenLastCalledWith(65_000);
      await help.get("r1");
      expect(spy).toHaveBeenLastCalledWith(3000);
    } finally {
      vi.unstubAllGlobals();
      spy.mockRestore();
    }
  });
});
