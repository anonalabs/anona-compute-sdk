// Refuse, or warn about, settings the stock e2b SDK would drop without a word.
//
// e2b rebuilds the request from the keys it knows, so a misspelled denyOut or sandbox.fork({ network }) succeeds
// with the setting missing. Where that changes who can reach the sandbox or what it can reach (the network
// settings), whether it is paused or deleted (lifecycle, and the options of kill and setTimeout), which sandboxes a
// listing returns (its filters), or what a link or token grants, the call is refused before any request; anything
// else is ignored with a warning, once per key.
//
// Types are gone at runtime, so the known keys are listed here; test/guard.test.ts compares them with the
// installed e2b's types and fails when e2b adds or removes one. With an e2b outside TESTED_E2B, or one whose
// version cannot be read (a bundle, a browser), network and lifecycle settings only warn (unless nothing known is
// set): a newer e2b may know a key we do not list. Listing filters, kill, setTimeout and our own link and token
// calls are refused whatever the version.
import { InvalidArgumentError } from "e2b";

/** e2b's keys, by the name of its type. */
export const E2B_KEYS = {
  ConnectionOpts: ["apiKey", "validateApiKey", "domain", "apiUrl", "sandboxUrl", "debug", "requestTimeoutMs", "retries", "logger", "headers", "proxy", "httpVersion", "apiHeaders", "signal"],
  SandboxOpts: ["idempotencyKey", "template", "metadata", "envs", "timeoutMs", "cpuCount", "memoryMB", "secure", "allowInternetAccess", "mcp", "network", "iam", "volumeMounts", "sandboxUrl", "lifecycle"],
  SandboxConnectOpts: ["timeoutMs", "onResume"],
  SandboxForkOpts: ["count", "timeoutMs"],
  SandboxPauseOpts: ["mode", "keepMemory", "strict"],
  SandboxListOpts: ["query", "order", "limit", "nextToken"],
  SandboxListQuery: ["metadata", "state", "startedAfter", "template"],
  SnapshotListOpts: ["sandboxId", "name", "limit", "nextToken"],
  SandboxNetworkOpts: ["allowOut", "denyOut", "rules", "egressProxy", "dnsServers", "allowPublicTraffic", "exposeLocalhostPorts", "maskRequestHost", "httpsPorts"],
  SandboxNetworkUpdate: ["allowOut", "denyOut", "rules", "egressProxy", "dnsServers", "allowInternetAccess"],
  SandboxNetworkRule: ["transform"],
  SandboxNetworkTransform: ["headers"],
  SandboxEgressProxyOpts: ["address", "username", "password", "tls"],
  SandboxEgressProxyTLSOpts: ["serverName", "caCert"],
  SandboxLifecycle: ["onTimeout", "autoResume", "pausedRetentionMs"],
  SandboxOnTimeout: ["action", "mode", "keepMemory"],
} as const satisfies Record<string, readonly string[]>;

/** Keys of the lists above that the oldest supported e2b (the pinned one) does not have yet. */
export const NEWER_KEYS: Partial<Record<keyof typeof E2B_KEYS, readonly string[]>> = {
  SandboxOpts: ["cpuCount", "memoryMB"],
  SandboxPauseOpts: ["strict"],
  SandboxNetworkOpts: ["exposeLocalhostPorts"],
  SandboxLifecycle: ["pausedRetentionMs"],
};

export const CONNECTION_KEYS: readonly string[] = E2B_KEYS.ConnectionOpts;

/** The e2b releases the lists above were compared with. */
export const TESTED_E2B = { oldest: "2.61.0", newest: "2.68.0" } as const;

type VersionReader = () => string | undefined;

const installedE2bVersion: VersionReader = () => {
  try {
    // Not an import of node:module: that would break a bundle for the browser.
    const { createRequire } = process.getBuiltinModule("node:module");
    return (createRequire(import.meta.url)("e2b/package.json") as { version?: string }).version;
  } catch {
    return undefined;
  }
};

let readVersion = installedE2bVersion;
let current: boolean | undefined;

const ordinal = (version: string) => version.split(/[.+-]/, 3).reduce((sum, part) => sum * 100_000 + Number(part), 0);

/** Whether the installed e2b is one the lists above are known to be right for. */
function listsAreCurrent(): boolean {
  if (current === undefined) {
    const version = readVersion();
    current = version !== undefined && ordinal(version) >= ordinal(TESTED_E2B.oldest) && ordinal(version) <= ordinal(TESTED_E2B.newest);
  }
  return current;
}

const plain = (s: string) => s.replace(/_/g, "").toLowerCase();

/** Edit distance, for one- or two-letter typos. */
function distance(a: string, b: string): number {
  let row = Array.from({ length: b.length + 1 }, (_, i) => i);
  for (let i = 1; i <= a.length; i++) {
    const next = [i];
    for (let j = 1; j <= b.length; j++) {
      next[j] = Math.min(next[j - 1]! + 1, row[j]! + 1, row[j - 1]! + (a[i - 1] === b[j - 1] ? 0 : 1));
    }
    row = next;
  }
  return row[b.length]!;
}

export type Aliases = Record<string, string>;

function hint(key: string, known: readonly string[], aliases: Aliases): string | undefined {
  if (Object.hasOwn(aliases, key)) return `${key}: ${aliases[key]}`;
  const match =
    known.find((k) => plain(k) === plain(key)) ?? (key.length > 3 ? known.find((k) => distance(plain(k), plain(key)) <= (key.length > 6 ? 2 : 1)) : undefined);
  return match ? `${key}: did you mean ${match}?` : undefined;
}

/** The keys of `value` that are set and not in `known`. A key set to undefined or null asks for nothing. */
function unknownKeys(value: unknown, known: readonly string[]): string[] {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return [];
  return Object.entries(value)
    .filter(([k, v]) => !known.includes(k) && v !== undefined && v !== null)
    .map(([k]) => k)
    .sort();
}

/** Throw InvalidArgumentError if `value` holds a key that is not in `known`, whatever e2b is installed. */
export function requireKnown(where: string, value: unknown, known: readonly string[], aliases: Aliases = {}): void {
  const unknown = unknownKeys(value, known);
  if (unknown.length === 0) return;
  const hints = unknown.map((k) => hint(k, known, aliases));
  const tail = hints.every(Boolean) ? hints.join(" ") : `It takes ${[...known].sort().join(", ")}`;
  throw new InvalidArgumentError(`${where} does not take ${unknown.join(", ")}; nothing was sent. ${tail}`);
}

/**
 * `requireKnown` for network and lifecycle settings: with an e2b the lists are not known to be right for, it warns instead.
 */
export function refuseUnknown(where: string, value: unknown, known: readonly string[], aliases: Aliases = {}): void {
  (listsAreCurrent() ? requireKnown : warnUnknown)(where, value, known, aliases);
}

const warned = new Set<string>();

/** Warn, once per key per process, about options the call ignores. */
export function warnUnknown(where: string, value: unknown, known: readonly string[], aliases: Aliases = {}): void {
  for (const key of unknownKeys(value, known)) {
    if (warned.has(key)) continue;
    warned.add(key);
    const tip = hint(key, known, aliases);
    const effect = listsAreCurrent() ? "it is ignored" : "it may be ignored";
    console.warn(`anona-compute: ${where} does not take ${key}; ${effect}.${tip ? ` ${tip}` : ""}`);
  }
}

/** For tests: forget what was warned about, and read the e2b version with `reader` (the installed one if none). */
export function resetGuard(reader: VersionReader = installedE2bVersion): void {
  warned.clear();
  readVersion = reader;
  current = undefined;
}

/** The nested checks of a `network` object, on create or (with `known`) on an update. */
/**
 * Throw when settings are given but none that would be sent is set: every key holding a value is one we do not
 * list. That got past refuseUnknown only as a warning (an e2b outside the tested range), and e2b would drop it,
 * leaving a sandbox with the default network instead of the one asked for. Applies in every e2b version.
 */
export function refuseNothingKnown(where: string, value: unknown, known: readonly string[]): void {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return;
  const v = value as Record<string, unknown>;
  const given = (k: string) => v[k] !== undefined && v[k] !== null;
  const unknown = Object.keys(v).filter((k) => !known.includes(k) && given(k));
  if (unknown.length > 0 && !known.some(given)) {
    throw new InvalidArgumentError(
      `${where}: ${unknown.join(", ")} would not be sent and nothing else is set; nothing was sent. ` +
        `It takes ${[...known].join(", ")}`,
    );
  }
}

export function checkNetwork(network: unknown, known: readonly string[] = E2B_KEYS.SandboxNetworkOpts, where = "network"): void {
  const aliases: Aliases = known.includes("allowInternetAccess")
    ? {}
    : { allowInternetAccess: "it goes beside network, not inside it", allow_internet_access: "use allowInternetAccess, beside network" };
  refuseUnknown(where, network, known, aliases);
  refuseNothingKnown(where, network, known);
  const n = (network ?? {}) as { rules?: unknown; egressProxy?: { tls?: unknown } };
  if (n.rules !== null && typeof n.rules === "object") {
    const hosts = n.rules instanceof Map ? [...n.rules.entries()] : Object.entries(n.rules);
    for (const [host, rules] of hosts) {
      if (!Array.isArray(rules)) continue;
      rules.forEach((rule: { transform?: unknown } | null, i) => {
        const at = `${where}.rules[${JSON.stringify(host)}][${i}]`;
        refuseUnknown(at, rule, E2B_KEYS.SandboxNetworkRule);
        refuseUnknown(`${at}.transform`, rule?.transform, E2B_KEYS.SandboxNetworkTransform);
      });
    }
  }
  refuseUnknown(`${where}.egressProxy`, n.egressProxy, E2B_KEYS.SandboxEgressProxyOpts);
  // "enabled" is let through: e2b refuses it itself, saying what to pass instead.
  refuseUnknown(`${where}.egressProxy.tls`, n.egressProxy?.tls, [...E2B_KEYS.SandboxEgressProxyTLSOpts, "enabled"]);
}

const CREATE_KEYS = [...E2B_KEYS.SandboxOpts, ...CONNECTION_KEYS, "waitForCapacityMs", "onCapacityWait", "tailscale"];
const CONNECT_KEYS = [...E2B_KEYS.SandboxConnectOpts, ...CONNECTION_KEYS, "waitForCapacityMs", "onCapacityWait"];

export function checkCreate(opts: unknown): void {
  const o = (opts ?? {}) as { network?: unknown; lifecycle?: { onTimeout?: unknown } };
  checkNetwork(o.network);
  // A dropped lifecycle setting leaves the sandbox to be deleted at its deadline, not paused.
  for (const [where, value, known] of [
    ["lifecycle", o.lifecycle, E2B_KEYS.SandboxLifecycle],
    ["lifecycle.onTimeout", o.lifecycle?.onTimeout, E2B_KEYS.SandboxOnTimeout],
  ] as const) {
    refuseUnknown(where, value, known);
    refuseNothingKnown(where, value, known);
  }
  refuseMisplacedLifecycle(opts);
  warnUnknown("Sandbox.create", opts, CREATE_KEYS, { size: "use withSize(opts, size)" });
}

/**
 * Refuse `lifecycle` or `timeoutMs` misspelled, or a lifecycle setting put beside it: dropped, the sandbox is
 * deleted at the default deadline instead of paused or kept for as long as asked.
 */
function refuseMisplacedLifecycle(opts: unknown): void {
  const inside = 'it goes in lifecycle: { onTimeout: "pause" }';
  const meant = ["lifecycle", "timeoutMs", "autoPause", "onTimeout", "autoResume"];
  const dropped = Object.entries(opts ?? {}).filter(([k]) => !CREATE_KEYS.includes(k) && hint(k, meant, {}));
  const aliases = Object.fromEntries(
    dropped.filter(([k]) => !hint(k, ["lifecycle", "timeoutMs"], {})).map(([k]) => [k, inside]),
  );
  requireKnown("Sandbox.create", Object.fromEntries(dropped), CREATE_KEYS, aliases);
}

/** Refuse a misspelled `timeoutMs` on connect: dropped, the sandbox gets the default deadline. */
function refuseMisspelledTimeout(where: string, opts: unknown, known: readonly string[]): void {
  const dropped = Object.entries(opts ?? {}).filter(([k]) => !known.includes(k) && hint(k, ["timeoutMs"], {}));
  requireKnown(where, Object.fromEntries(dropped), known);
}

/**
 * For calls that delete a sandbox or set when it ends: refuse any option but a misspelled connection option,
 * which only changes how the request is made (that one warns).
 */
function checkEnding(where: string, opts: unknown, tip: string): void {
  const lost = Object.entries(opts ?? {}).filter(([k]) => !CONNECTION_KEYS.includes(k) && !hint(k, CONNECTION_KEYS, {}));
  requireKnown(where, Object.fromEntries(lost), CONNECTION_KEYS, Object.fromEntries(lost.map(([k]) => [k, tip])));
  warnUnknown(where, opts, CONNECTION_KEYS);
}

export function checkKill(opts: unknown): void {
  checkEnding("kill", opts, "kill deletes the sandbox; to keep its state call createSnapshot() first, or pause()");
}

export function checkSetTimeout(opts: unknown): void {
  checkEnding("setTimeout", opts, "setTimeout only moves the deadline; what happens then is create({ lifecycle: { onTimeout } })");
}

export function checkConnect(opts: unknown): void {
  refuseMisspelledTimeout("Sandbox.connect", opts, CONNECT_KEYS);
  warnUnknown("Sandbox.connect", opts, CONNECT_KEYS);
}

/** Settings of `fork` that would change the copy's network. */
const FORK_NETWORK_KEYS = ["network", "allowInternetAccess", "allow_internet_access"];

export function checkFork(opts: unknown): void {
  const set = "a fork has the settings of the sandbox it copies";
  const aliases = { network: set, allowInternetAccess: set, allow_internet_access: set, envs: set, metadata: set, lifecycle: set };
  const known = [...E2B_KEYS.SandboxForkOpts, ...CONNECTION_KEYS, "waitForCapacityMs", "onCapacityWait"];
  const network = Object.fromEntries(Object.entries(opts ?? {}).filter(([k]) => FORK_NETWORK_KEYS.includes(k)));
  refuseUnknown("fork", network, known, aliases);
  warnUnknown("fork", opts, known, aliases);
}

export function checkPause(opts: unknown): void {
  warnUnknown("pause", opts, [...E2B_KEYS.SandboxPauseOpts, ...CONNECTION_KEYS]);
}

/**
 * Refuse a query filter passed beside `query`, not in it: dropped, the listing would be every sandbox. A key the
 * call takes at its top level is let through.
 */
function refuseFilters(where: string, opts: unknown, known: readonly string[], tip: (filter: string) => string): void {
  const filters = new Map(E2B_KEYS.SandboxListQuery.map((k) => [plain(k), k]));
  const dropped = Object.entries(opts ?? {}).filter(([k]) => !known.includes(k) && filters.has(plain(k)));
  requireKnown(where, Object.fromEntries(dropped), known, Object.fromEntries(dropped.map(([k]) => [k, tip(filters.get(plain(k))!)])));
}

export function checkList(opts: unknown): void {
  const known = [...E2B_KEYS.SandboxListOpts, ...CONNECTION_KEYS];
  refuseFilters("Sandbox.list", opts, known, (k) => `pass it in query: { query: { ${k} } }`);
  warnUnknown("Sandbox.list", opts, known);
  warnUnknown("Sandbox.list query", (opts as { query?: unknown } | undefined)?.query, E2B_KEYS.SandboxListQuery);
}

export function checkListSnapshots(opts: unknown, keys: readonly string[] = E2B_KEYS.SnapshotListOpts): void {
  const known = [...keys, ...CONNECTION_KEYS];
  refuseFilters("listSnapshots", opts, known, () => "snapshots cannot be filtered by it");
  warnUnknown("listSnapshots", opts, known);
}
