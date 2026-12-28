// Settings the stock e2b SDK drops without a word are refused, or warned about, before any request; the Anona calls
// honour the caller's signal and proxy.
import { readFileSync } from "node:fs";
import { createServer } from "node:http";
import { connect, type AddressInfo } from "node:net";

import { InvalidArgumentError } from "e2b";
import ts from "typescript";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { E2B_KEYS, NEWER_KEYS, resetGuard, TESTED_E2B } from "../src/guard.js";
import { askForHelp, Sandbox } from "../src/index.js";
import { API_KEY, FakeGateway } from "./fake-gateway.js";

const spyOnWarn = () => vi.spyOn(console, "warn").mockImplementation(() => {});
let gw: FakeGateway;
let savedKey: string | undefined;
let warn: ReturnType<typeof spyOnWarn>;

beforeEach(async () => {
  resetGuard();
  warn = spyOnWarn();
  savedKey = process.env.ANONA_API_KEY;
  process.env.ANONA_API_KEY = API_KEY;
  gw = await new FakeGateway().start();
});

afterEach(async () => {
  warn.mockRestore();
  if (savedKey === undefined) delete process.env.ANONA_API_KEY;
  else process.env.ANONA_API_KEY = savedKey;
  await gw.stop();
});

const opts = () => ({ apiUrl: gw.url, apiKey: API_KEY });
const create = (o: object) => Sandbox.create({ apiUrl: gw.url, ...o } as never);

/** `call` must fail with InvalidArgumentError matching `match`, having sent nothing. */
async function refused(call: () => unknown, match: RegExp) {
  const sent = gw.requests.length;
  const result = (async () => await call())();
  await expect(result).rejects.toThrow(match);
  await expect(result).rejects.toBeInstanceOf(InvalidArgumentError);
  expect(gw.requests.length).toBe(sent);
}

/** `call` twice: both send a request, and each expected warning comes once. The fake gateway may answer 404. */
async function warns(call: () => unknown, ...matches: RegExp[]) {
  resetGuard();
  warn.mockClear();
  for (let i = 0; i < 2; i++) {
    const sent = gw.requests.length;
    await (async () => await call())().catch((e: unknown) => expect(String(e)).not.toMatch(/nothing was sent/));
    expect(gw.requests.length, "an ignored setting must not stop the request").toBeGreaterThan(sent);
  }
  expect(warn.mock.calls.map((c) => String(c[0]))).toEqual(matches.map((m) => expect.stringMatching(m)));
}

describe("create", () => {
  it.each([
    [{ allow_out: ["a.com"] }, /did you mean allowOut/],
    [{ deny_out: ["0.0.0.0/0"] }, /did you mean denyOut/],
    [{ denyout: [] }, /did you mean denyOut/],
    [{ allow_public_traffic: false }, /did you mean allowPublicTraffic/],
    [{ allowInternetAccess: false }, /beside network/],
    [{ rulesL7: [] }, /network does not take rulesL7/],
    [{ rules: { "a.com": [{ transform: { headers: {} }, methods: ["GET"] }] } }, /rules\["a.com"\]\[0\] does not take methods/],
    [{ rules: { "a.com": [{ transforms: [] }] } }, /did you mean transform/],
    [{ rules: { "a.com": [{ transform: { header: {} } }] } }, /did you mean headers/],
    [{ egressProxy: { address: "p:1", user: "u" } }, /egressProxy does not take user/],
    [{ egressProxy: { address: "p:1", tls: { server_name: "a" } } }, /did you mean serverName/],
  ])("refuses network %j", async (network, match) => {
    await refused(() => create({ network }), match);
    await refused(() => Sandbox.create("base", { apiUrl: gw.url, network } as never), match);
  });

  it.each([
    [{ onTimeout: "pause", on_timeout: "pause" }, /did you mean onTimeout/],
    [{ on_timout: "pause" }, /did you mean onTimeout/],
    [{ onTimeout: "pause", auto_resume: true }, /did you mean autoResume/],
    [{ onTimeout: "pause", paused_retention_ms: 1 }, /lifecycle does not take paused_retention_ms/],
    [{ onTimeout: { action: "pause", keep_memory: false } }, /did you mean keepMemory/],
    [{ onTimeout: { actoin: "pause" } }, /lifecycle.onTimeout does not take actoin/],
  ])("refuses lifecycle %j", async (lifecycle, match) => {
    await refused(() => create({ lifecycle }), match);
    await refused(() => Sandbox.create("base", { apiUrl: gw.url, lifecycle } as never), match);
  });

  it.each([
    [{ lifeCycle: { onTimeout: "pause" } }, /did you mean lifecycle/],
    [{ lifecyle: { onTimeout: "pause" } }, /did you mean lifecycle/],
    [{ autoPause: true }, /autoPause: it goes in lifecycle/],
    [{ onTimeout: "pause" }, /onTimeout: it goes in lifecycle/],
  ])("refuses lifecycle misspelled or misplaced %j", async (o, match) => {
    await refused(() => create(o), match);
  });

  it("sends what e2b knows", async () => {
    await create({ network: { denyOut: ["8.8.8.8/32"], allowOut: undefined }, lifecycle: { onTimeout: "pause" } });
    const body = gw.requests.at(-1)!.body as { network: { denyOut: string[] }; autoPause: boolean };
    expect([body.network.denyOut, body.autoPause]).toEqual([["8.8.8.8/32"], true]);
  });

  it("warns once about any other unknown option, on create and connect", async () => {
    const sbx = await create({ envVars: {} });
    await create({ envVars: {} });
    await Sandbox.connect(sbx.sandboxId, { ...opts(), idle_ms: 1 } as never);
    await sbx.connect({ idle_ms: 1 } as never);
    expect(warn.mock.calls.map((c) => String(c[0]))).toEqual([
      expect.stringMatching(/does not take envVars; it is ignored/),
      expect.stringMatching(/does not take idle_ms/),
    ]);
  });

  it("refuses a misspelled timeoutMs on create and connect: the default deadline would delete it early", async () => {
    await refused(() => create({ timeout_ms: 600_000 }), /does not take timeout_ms; nothing was sent. timeout_ms: did you mean timeoutMs\?/);
    await refused(() => create({ timeout: 600_000 }), /did you mean timeoutMs/);
    const sbx = await create({ timeoutMs: 600_000 });
    await refused(() => Sandbox.connect(sbx.sandboxId, { ...opts(), timeout_ms: 600_000 } as never), /did you mean timeoutMs/);
    await refused(() => sbx.connect({ timeout: 600_000 } as never), /did you mean timeoutMs/);
    await create({ timeout_ms: undefined });
  });

  it("tailscale: false takes the request out of copied metadata", async () => {
    const metadata = { "anona.tailscale": "true", job: "a" };
    await create({ metadata, tailscale: false });
    expect((gw.requests.at(-1)!.body as { metadata: object }).metadata).toEqual({ job: "a" });
    expect(metadata["anona.tailscale"]).toBe("true");
    await create({ metadata });
    expect((gw.requests.at(-1)!.body as { metadata: object }).metadata).toEqual(metadata);
  });
});

describe("other calls", () => {
  it("fork refuses network settings, static and instance", async () => {
    const sbx = await create({});
    for (const o of [{ network: { denyOut: [] } }, { allowInternetAccess: false }, { allow_internet_access: false }]) {
      await refused(() => sbx.fork(o as never), /fork does not take/);
      await refused(() => Sandbox.fork(sbx.sandboxId, { ...opts(), ...o } as never), /a fork has the settings/);
    }
    expect(await sbx.fork({ count: 1, timeoutMs: 60_000 })).toHaveLength(1);
    expect(await Sandbox.fork(sbx.sandboxId, { ...opts(), count: 1 })).toHaveLength(1);
  });

  it("fork warns about any other option", async () => {
    const sbx = await create({});
    await warns(() => sbx.fork({ envs: {} } as never), /does not take envs; it is ignored. envs: a fork has/);
    await warns(() => Sandbox.fork(sbx.sandboxId, { ...opts(), Count: 3 } as never), /did you mean count/);
  });

  it("pause warns about unknown settings", async () => {
    const sbx = await create({});
    await warns(() => sbx.pause({ keep_memory: false } as never), /did you mean keepMemory/);
    await warns(() => sbx.betaPause({ Mode: "memory" } as never), /did you mean mode/);
    await warns(() => Sandbox.pause(sbx.sandboxId, { ...opts(), Strict: true } as never), /did you mean strict/);
  });

  it.each([
    ["the pinned e2b", undefined],
    ["a newer e2b", () => "99.0.0"],
    ["an unreadable version", () => undefined],
  ])("kill and setTimeout refuse unknown options, with %s", async (_, reader) => {
    const sbx = await create({});
    resetGuard(reader);
    const id = sbx.sandboxId;
    for (const o of [{ keepSnapshot: true }, { keepSnapshott: true }, { onTimeout: "pause" }, { on_timout: "pause" }, { onTimeout: { actoin: "pause" } }]) {
      await refused(() => sbx.kill(o as never), /kill does not take .*createSnapshot/);
      await refused(() => Sandbox.kill(id, { ...opts(), ...o } as never), /kill does not take/);
      await refused(() => sbx.setTimeout(300_000, o as never), /setTimeout does not take .*only moves the deadline/);
      await refused(() => Sandbox.setTimeout(id, 300_000, { ...opts(), ...o } as never), /setTimeout does not take/);
    }
    for (const call of [
      () => sbx.setTimeout(300_000, { requestTimeoutMs: 5000, onTimeout: undefined } as never),
      () => Sandbox.setTimeout(id, 300_000, opts()),
      () => sbx.kill({ requestTimeoutMs: 5000 }),
    ]) {
      const sent = gw.requests.length;
      await call();
      expect(gw.requests.length).toBe(sent + 1);
    }
    expect(warn).not.toHaveBeenCalled();
  });

  it("kill and setTimeout only warn about a misspelled connection option", async () => {
    const sbx = await create({});
    await warns(() => sbx.setTimeout(300_000, { requestTimeoutM: 5 } as never), /did you mean requestTimeoutMs/);
    await warns(() => sbx.kill({ requestTimeoutM: 5 } as never), /did you mean requestTimeoutMs/);
  });

  it("e2b's create still kills a sandbox of a too old template", async () => {
    const json = gw.sandboxJson.bind(gw);
    gw.sandboxJson = ((...a: Parameters<typeof json>) => ({ ...json(...a), envdVersion: "0.0.1" })) as typeof gw.sandboxJson;
    await expect(create({ metadata: { a: "b" }, lifecycle: { onTimeout: "pause" } })).rejects.toThrow(/update the template/);
    expect(gw.requests.at(-1)!.method).toBe("DELETE");
  });

  it.each([
    ["the pinned e2b", undefined],
    ["a newer e2b", () => "99.0.0"],
    ["an unreadable version", () => undefined],
  ])("list and listSnapshots refuse filters outside query, with %s", async (_, reader) => {
    const sbx = await create({});
    resetGuard(reader);
    for (const [o, key] of [[{ metadata: { job: "a" } }, "metadata"], [{ state: ["running"] }, "state"], [{ started_after: 1 }, "startedAfter"], [{ template: "base" }, "template"]] as const) {
      await refused(() => Sandbox.list({ ...opts(), ...o } as never), new RegExp(`pass it in query: \\{ query: \\{ ${key} \\}`));
      await refused(() => Sandbox.listSnapshots({ ...opts(), ...o } as never), /cannot be filtered/);
      await refused(() => sbx.listSnapshots(o as never), /cannot be filtered/);
    }
  });

  it("list and listSnapshots warn about other unknown keys", async () => {
    const sbx = await create({});
    const list = (o: object) => Sandbox.list({ ...opts(), ...o } as never).nextItems();
    await warns(() => list({ limt: 1 }), /did you mean limit/);
    await warns(() => list({ query: { meta: {} } }), /Sandbox.list query does not take meta/);
    await warns(() => Sandbox.listSnapshots({ ...opts(), sandbox_id: "x" } as never).nextItems(), /did you mean sandboxId/);
    await warns(() => sbx.listSnapshots({ limt: 1 } as never).nextItems(), /did you mean limit/);
  });

  it.each([
    ["the pinned e2b", undefined],
    ["a newer e2b", () => "99.0.0"],
    ["an unreadable version", () => undefined],
  ])("links and tokens refuse unknown options, with %s", async (_, reader) => {
    const sbx = await create({});
    resetGuard(reader);
    const id = sbx.sandboxId;
    await refused(() => sbx.live.desktopUrl({ scope: "view" } as never), /use control: false/);
    await refused(() => sbx.live.desktopUrl({ readOnly: true } as never), /use control: false/);
    await refused(() => sbx.live.token({ readOnly: true } as never), /use scope: "view"/);
    await refused(() => sbx.live.token({ ttlSeconds: 60 } as never), /did you mean ttl/);
    await refused(() => sbx.live.url({ channels: ["pty"] } as never), /did you mean mode/);
    await refused(() => sbx.live.revokeAll({ nope: 1 } as never), /does not take nope/);
    await refused(() => sbx.createPreviewLink(3000, { ttlSeconds: 60 } as never), /ttlSeconds: did you mean ttl\?/);
    await refused(() => Sandbox.createSandboxPreviewLink(id, 3000, { ...opts(), ttl_seconds: 60 } as never), /did you mean ttl/);
    await refused(() => sbx.ssh.certificate("ssh-ed25519 AAAA", { ttl: 60 } as never), /does not take ttl/);
    await refused(() => sbx.askForHelp({ reason: "x", timeout: 60 } as never), /did you mean timeoutSeconds/);
    await refused(() => sbx.help.request({ reason: "x", nope: 1 } as never), /does not take nope/);
    await refused(() => askForHelp({ reason: "x", nope: 1, env: { ANONA_HELP_URL: gw.url, ANONA_HELP_TOKEN: "t" } } as never), /does not take nope/);
    for (const call of [
      () => sbx.live.token({ readOnly: undefined } as never),
      () => sbx.live.desktopUrl({ control: false, scope: null } as never),
      () => sbx.createPreviewLink(3000, { ttlSeconds: undefined } as never),
      () => Sandbox.createSandboxPreviewLink(id, 3000, { ...opts(), ttl_seconds: null } as never),
    ]) {
      const sent = gw.requests.length;
      await call();
      expect(gw.requests.length).toBe(sent + 1);
    }
  });

  it("undefined and null values are not unknown", async () => {
    const sbx = await create({ network: { nope: undefined, rules: { "a.com": [{ nope: null }] } }, lifecycle: { onTimeout: "pause", nope: undefined } });
    const calls: (() => Promise<unknown>)[] = [
      () => sbx.fork({ network: undefined, allowInternetAccess: null, envs: undefined } as never),
      () => sbx.updateNetwork({ denyOut: ["8.8.8.8/32"], nope: undefined } as never),
      () => Sandbox.list({ ...opts(), metadata: undefined } as never).nextItems(),
      () => sbx.listSnapshots({ metadata: null } as never).nextItems(),
      () => sbx.live.token({ readOnly: undefined } as never),
      () => sbx.pause({ nope: undefined } as never),
    ];
    for (const call of calls) {
      const sent = gw.requests.length;
      await call().catch((e: unknown) => expect(String(e)).not.toMatch(/nothing was sent/));
      expect(gw.requests.length, String(call)).toBeGreaterThan(sent);
    }
    expect(warn).not.toHaveBeenCalled();
    // Nothing but unknown keys set to undefined would be an empty update, which clears the outbound policy.
    await refused(() => sbx.updateNetwork({ denyout: undefined } as never), /nothing is set/);
  });

  it.each([
    ["pinned", undefined],
    ["newer than tested", () => "2.69.0"],
    ["unreadable", () => undefined],
  ])("an e2b %s: network settings with nothing known set are refused", async (_, reader) => {
    const sbx = await create({});
    resetGuard(reader as never);
    try {
      for (const [call, match] of [
        [() => sbx.updateNetwork({ denyOutt: ["8.8.8.8/32"] } as never), /nothing is set|would not be sent|does not take denyOutt/],
        [() => sbx.updateNetwork({ denyOutt: ["8.8.8.8/32"], denyOut: undefined } as never), /nothing is set|would not be sent|does not take denyOutt/],
        [() => sbx.updateNetwork({ denyOut: undefined } as never), /nothing is set/],
        [() => create({ network: { denyOutt: ["8.8.8.8/32"] } as never }), /would not be sent|does not take denyOutt/],
        [() => create({ network: { denyOutt: ["8.8.8.8/32"], allowOut: undefined } as never }), /would not be sent|does not take denyOutt/],
      ] as const) {
        await refused(call, match);
      }
      // A known key set to undefined alone on create asks for the default network, as before.
      const sent = gw.requests.length;
      await create({ network: { allowOut: undefined } });
      expect(gw.requests.length).toBeGreaterThan(sent);
    } finally {
      resetGuard();
    }
  });

  it.each([
    ["pinned", undefined],
    ["newer than tested", () => "2.69.0"],
    ["unreadable", () => undefined],
  ])("an e2b %s: lifecycle with nothing known set is refused", async (_, reader) => {
    resetGuard(reader);
    await refused(() => create({ lifecycle: { on_timout: "pause" } }), /on_timout/);
    await refused(() => create({ lifecycle: { onTimeout: { actoin: "pause" } } }), /actoin/);
    await refused(() => create({ lifeCycle: { onTimeout: "pause" } }), /did you mean lifecycle/);
    await create({ lifecycle: { onTimeout: "pause" } });
    expect((gw.requests.at(-1)!.body as { autoPause: boolean }).autoPause).toBe(true);
  });

  it.each([
    ["newer than tested", () => "2.69.0"],
    ["older than tested", () => "2.60.9"],
    ["unreadable", () => undefined],
  ])("an e2b %s: network and lifecycle settings only warn", async (_, reader) => {
    const sbx = await create({});
    for (const call of [
      () => create({ network: { newThing: 1, denyOut: ["8.8.8.8/32"] } as never }),
      () => create({ lifecycle: { newThing: 1, onTimeout: "pause" } as never }),
      () => create({ lifecycle: { onTimeout: { action: "pause", newThing: 1 } } as never }),
      () => sbx.fork({ network: {} } as never),
      () => sbx.updateNetwork({ newThing: 1, denyOut: ["8.8.8.8/32"] } as never),
    ]) {
      resetGuard(reader);
      warn.mockClear();
      for (let i = 0; i < 2; i++) {
        const sent = gw.requests.length;
        await call();
        expect(gw.requests.length).toBeGreaterThan(sent);
      }
      expect(warn.mock.calls.map((c) => String(c[0]))).toEqual([expect.stringMatching(/it may be ignored/)]);
    }
  });

  it("updateNetwork checks the rules too", async () => {
    const sbx = await create({});
    await refused(() => sbx.updateNetwork({ rules: { "a.com": [{ match: 1 }] } } as never), /does not take match/);
  });
});

describe("signal and proxy", () => {
  it("an aborted signal sends nothing", async () => {
    const sbx = await create({});
    const signal = AbortSignal.abort();
    const id = sbx.sandboxId;
    const calls: (() => Promise<unknown>)[] = [
      () => sbx.rollback("snap", { signal }),
      () => Sandbox.rollbackSandbox(id, "snap", { ...opts(), signal }),
      () => sbx.makePortPublic(3000, { signal }),
      () => Sandbox.makeSandboxPortPublic(id, 3000, { ...opts(), signal }),
      () => Sandbox.makeSandboxPortPrivate(id, 3000, { ...opts(), signal }),
      () => sbx.getAccess({ signal }),
      () => Sandbox.getSandboxAccess(id, { ...opts(), signal }),
      () => sbx.rename("a", { signal }),
      () => Sandbox.renameSandbox(id, "a", { ...opts(), signal }),
      () => sbx.createPreviewLink(3000, { signal }),
      () => Sandbox.createSandboxPreviewLink(id, 3000, { ...opts(), signal }),
      () => sbx.revokePreviewLinks({ signal }),
      () => Sandbox.revokeSandboxPreviewLinks(id, { ...opts(), signal }),
      () => sbx.live.token({ signal }),
      () => sbx.live.url({ signal }),
      () => sbx.live.desktopUrl({ signal }),
      () => sbx.live.revokeAll({ signal }),
      () => sbx.ssh.certificate("ssh-ed25519 AAAA", { signal }),
      () => sbx.idlePause.get({ signal }),
      () => sbx.idlePause.set(5, { signal }),
      () => sbx.idlePause.off({ signal }),
      () => sbx.help.request({ reason: "x", signal }),
      () => sbx.help.get("h", 0, { signal }),
      () => sbx.help.done("h", { signal }),
      () => sbx.askForHelp({ reason: "x", signal }),
      () => sbx.updateNetwork({ allowPublicTraffic: false }, { signal }),
      () => Sandbox.updateNetwork(id, { allowPublicTraffic: false }, { ...opts(), signal }),
    ];
    const sent = gw.requests.length;
    for (const call of calls) await expect(call(), String(call)).rejects.toThrow(/abort/i);
    expect(gw.requests.length).toBe(sent);
  });

  it("the Anona calls go through the proxy", async () => {
    const tunnelled: string[] = [];
    const proxy = createServer();
    const sockets: { destroy(): void }[] = [];
    proxy.on("connect", (req, client, head) => {
      tunnelled.push(req.url!);
      const [host, port] = req.url!.split(":");
      const upstream = connect(Number(port), host, () => {
        client.write("HTTP/1.1 200 Connection Established\r\n\r\n");
        upstream.write(head);
        upstream.pipe(client);
        client.pipe(upstream);
      });
      sockets.push(client, upstream);
    });
    await new Promise<void>((r) => proxy.listen(0, "127.0.0.1", r));
    try {
      const url = `http://127.0.0.1:${(proxy.address() as AddressInfo).port}`;
      const id = (await create({})).sandboxId;
      await Sandbox.renameSandbox(id, "a", { ...opts(), proxy: url });
      expect(tunnelled).toEqual([new URL(gw.url).host]);
      expect(gw.requests.at(-1)).toMatchObject({ method: "PUT", path: `/v1/sandboxes/${id}/name`, body: { name: "a" } });
      expect(gw.requests.at(-1)!.headers["x-api-key"]).toBe(API_KEY);
      expect((await Sandbox.getSandboxAccess(id, { ...opts(), proxy: url })).sandboxId).toBe(id);
      await expect(Sandbox.renameSandbox("nope", "a", { ...opts(), proxy: url })).rejects.toThrow(/404: sandbox "nope" not found/);
    } finally {
      for (const s of sockets) s.destroy();
      proxy.close();
    }
  });
});

/** The member names of an interface or type of the pinned e2b, its object branches of a union included. */
function pinnedKeys(source: ts.SourceFile, name: string): string[] {
  const keys = new Set<string>();
  const members = (node: ts.Node) => {
    if (ts.isTypeLiteralNode(node) || ts.isInterfaceDeclaration(node)) {
      for (const m of node.members) if (ts.isPropertySignature(m)) keys.add(m.name.getText(source));
    } else if (ts.isUnionTypeNode(node) || ts.isIntersectionTypeNode(node)) node.types.forEach(members);
  };
  for (const s of source.statements) {
    if (ts.isInterfaceDeclaration(s) && s.name.text === name) members(s);
    if (ts.isTypeAliasDeclaration(s) && s.name.text === name) members(s.type);
  }
  return [...keys];
}

// Runs against whichever e2b is installed: the pinned (oldest supported) one in the regular checks, and the newest
// one in sdk/latest-e2b-check.sh. A key the installed e2b has that we do not list fails it, so a setting a newer
// e2b adds is never refused by us without this test going red first.
it("the known keys match the installed e2b's types", () => {
  const read = (rel: string) => readFileSync(new URL(rel, import.meta.url), "utf8");
  const installed = (JSON.parse(read("../node_modules/e2b/package.json")) as { version: string }).version;
  const pinned = (JSON.parse(read("../package.json")) as { devDependencies: Record<string, string> }).devDependencies.e2b;
  const newest = TESTED_E2B.newest.split(".").map(Number);
  const beyond = installed.split(".").map(Number).reduce((order, part, i) => order || part - newest[i]!, 0) > 0;
  expect(beyond, `e2b ${installed} is newer than TESTED_E2B.newest; raise it once the lists match`).toBe(false);
  const source = ts.createSourceFile("index.d.ts", read("../node_modules/e2b/dist/index.d.ts"), ts.ScriptTarget.Latest, true);
  for (const [name, ours] of Object.entries(E2B_KEYS) as [keyof typeof E2B_KEYS, readonly string[]][]) {
    // SandboxListQuery is the inline type of SandboxListOpts.query.
    const theirs = name === "SandboxListQuery" ? queryKeys(source) : pinnedKeys(source, name);
    const newer = NEWER_KEYS[name] ?? [];
    expect(theirs.filter((k) => !ours.includes(k)), `${name}: e2b ${installed} has keys we do not list; add them`).toEqual([]);
    expect(ours.filter((k) => !theirs.includes(k) && !newer.includes(k)), `${name}: listed, but not in e2b ${installed}`).toEqual([]);
    if (installed === pinned) {
      expect(theirs.filter((k) => newer.includes(k)), `${name}: listed as newer, but the pinned e2b has it`).toEqual([]);
    }
  }
});

function queryKeys(source: ts.SourceFile): string[] {
  for (const s of source.statements) {
    if (!ts.isInterfaceDeclaration(s) || s.name.text !== "SandboxListOpts") continue;
    for (const m of s.members) {
      if (ts.isPropertySignature(m) && m.name.getText(source) === "query" && m.type && ts.isTypeLiteralNode(m.type)) {
        return m.type.members.map((q) => q.name!.getText(source));
      }
    }
  }
  return [];
}
