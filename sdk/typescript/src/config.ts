import { AuthenticationError } from "e2b";

import { type CapacityWaitOpts, setCapacityWaitDefaults } from "./capacity.js";

/**
 * Environment mapping between Anona settings and the variables the E2B SDK reads.
 *
 * The e2b 2.61.0 JS SDK reads `E2B_API_KEY`, `E2B_DOMAIN`, `E2B_API_URL`
 * (deprecated), `E2B_SANDBOX_URL`, `E2B_DEBUG` and `E2B_HTTP_VERSION` through
 * `getEnvVar` in `ConnectionConfig`. Only the first three are mapped; no new
 * E2B variables are invented. `E2B_*` values always win over `ANONA_*`.
 */

/** Domain customers set as `E2B_DOMAIN`; the SDK derives `https://api.<domain>`. */
export const DEFAULT_DOMAIN = "compute.anonalabs.com";

/** Public API endpoint. */
export const DEFAULT_API_URL = `https://api.${DEFAULT_DOMAIN}`;

/** Environment variable the stock E2B SDK reads for the domain. */
export const DOMAIN_ENV = "E2B_DOMAIN";

/**
 * Anona variable -> the E2B variable it is copied to, in the order they are read:
 * the `anona-compute` CLI's `ANONA_COMPUTE_*` first, then `ANONA_*`, and `E2B_*`
 * only when neither Anona name is set (since 0.6.0; before, `E2B_*` came first),
 * as in the CLI.
 */
export const ENV_MAP = {
  ANONA_COMPUTE_API_KEY: "E2B_API_KEY",
  ANONA_COMPUTE_DOMAIN: "E2B_DOMAIN",
  ANONA_COMPUTE_API_URL: "E2B_API_URL",
  ANONA_API_KEY: "E2B_API_KEY",
  ANONA_DOMAIN: "E2B_DOMAIN",
  ANONA_API_URL: "E2B_API_URL",
} as const;

export interface AnonaDefaults {
  apiKey?: string;
  domain?: string;
  apiUrl?: string;
}

type Env = Record<string, string | undefined>;

function env(): Env {
  return typeof process === "undefined" ? {} : process.env;
}

/**
 * `value` if it is an Anona Compute key (`ac_`, legacy `e2b_`), else
 * undefined. `ANONA_API_KEY` is shared with Anona Memory, whose key must never
 * be sent to the compute API; the `anona-compute` CLI applies the same rule.
 */
export function computeKey(value: string | undefined): string | undefined {
  return value && /^(ac_|e2b_)/.test(value) ? value : undefined;
}

/**
 * Setting -> the variables that can supply it, in the order they are read: the
 * first one set wins. An option (or a value given to `configure()`) beats all of
 * them. `sdk/testdata/settings-precedence.json` holds the cases both SDKs are
 * tested on.
 */
const ENV_SOURCES: Record<keyof AnonaDefaults, readonly string[]> = {
  apiKey: ["ANONA_COMPUTE_API_KEY", "ANONA_API_KEY", "E2B_API_KEY"],
  domain: ["ANONA_COMPUTE_DOMAIN", "ANONA_DOMAIN", "E2B_DOMAIN"],
  apiUrl: ["ANONA_COMPUTE_API_URL", "ANONA_API_URL", "E2B_API_URL"],
};

/** Setting -> the E2B variable the stock SDK reads it from. */
const E2B_NAMES: Record<keyof AnonaDefaults, string> = {
  apiKey: "E2B_API_KEY",
  domain: "E2B_DOMAIN",
  apiUrl: "E2B_API_URL",
};

/**
 * Settings already warned about in this process, or set by `configure()`, whose
 * option makes the variables irrelevant. Keeps the warning to once per setting.
 */
const settled = new Set<keyof AnonaDefaults>();

/**
 * E2B variable -> the variable it was copied from and the value copied, for each
 * copy `applyEnv` made into `process.env`. Lets a later warning say that the
 * E2B name holds the SDK's own copy rather than something the user set. The
 * value is kept only to compare against; it is never printed.
 */
const copied = new Map<string, { from: string; value: string }>();

/**
 * E2B variable -> the value `configure()` wrote there from one of its options.
 * Such a value was chosen in code, so the credential guard treats it as an
 * option rather than as an `E2B_*` variable the user exported.
 */
const configured = new Map<string, string>();

/** Forget which settings were warned about and what was copied. For tests; not exported from the package root. */
export function resetEnvWarnings(): void {
  settled.clear();
  copied.clear();
  configured.clear();
}

function emitConfigWarning(message: string): void {
  const p = typeof process === "undefined" ? undefined : process;
  if (typeof p?.emitWarning === "function") {
    p.emitWarning(message, { type: "AnonaConfigWarning", code: "ANONA_ENV_CONFLICT" });
  } else {
    console.warn(message);
  }
}

type Pending = [keyof AnonaDefaults, string][];

/**
 * The warning for each setting whose variables are set to different values and
 * that was not warned about yet. `explicit` holds the call's own options: a
 * setting passed there (non-empty; E2B reads the variable for an empty string)
 * is skipped, because the variables are then irrelevant. Values are compared,
 * never printed: they include API keys.
 */
function envConflicts(e: Env, explicit?: AnonaDefaults): Pending {
  const out: Pending = [];
  const isProcessEnv = typeof process !== "undefined" && e === process.env;
  for (const [setting, names] of Object.entries(ENV_SOURCES) as [keyof AnonaDefaults, readonly string[]][]) {
    if (settled.has(setting) || explicit?.[setting]) continue;
    const found = names.filter((n) => {
      const v = n === "ANONA_API_KEY" ? computeKey(e[n]) : e[n];
      if (!v) return false;
      // An E2B variable still holding this SDK's copy, or configure()'s value,
      // is not something the user set beside the Anona one.
      const copy = isProcessEnv ? copied.get(n) : undefined;
      return !(copy && copy.value === v) && !(isProcessEnv && configured.get(n) === v);
    });
    if (new Set(found.map((n) => e[n])).size < 2) continue;
    const listed =
      found.length === 2
        ? `${found[0]} and ${found[1]} are both set`
        : `${found.slice(0, -1).join(", ")} and ${found[found.length - 1]} are all set`;
    out.push([setting, `anona-compute: ${listed} with different values; using ${found[0]}. Set only one of them.`]);
  }
  return out;
}

/** Emit each pending warning, marking its setting warned as it goes. */
function emitPending(pending: Pending): void {
  for (const [setting, message] of pending) {
    if (settled.has(setting)) continue;
    settled.add(setting);
    emitConfigWarning(message);
  }
}

/** The call's own connection options, as far as the Anona defaults care. */
export interface ExplicitOpts extends AnonaDefaults {
  debug?: boolean;
  sandboxUrl?: string;
}

/**
 * `https://api.<domain>` when `explicit` passes a domain but no API URL.
 *
 * E2B reads `E2B_API_URL` before it derives the URL from the domain, so without
 * this an API URL in the environment (`E2B_API_URL`, `ANONA_API_URL` or
 * `ANONA_COMPUTE_API_URL`) would beat a `domain` passed as an option. Undefined
 * in debug mode, where E2B uses its local URL.
 */
export function domainApiUrl(explicit: ExplicitOpts | undefined, e: Env = env()): string | undefined {
  if (!explicit?.domain || explicit.apiUrl) return undefined;
  const debug = explicit.debug ?? (e.E2B_DEBUG || "false").toLowerCase() === "true";
  return debug ? undefined : `https://api.${explicit.domain}`;
}

/**
 * `[value, source]` of a setting as given, without deriving anything: source is
 * "option", "code" (`configure()`), the variable it comes from, or undefined.
 * Order: the option, `configure()`'s value, then `ANONA_COMPUTE_*`, `ANONA_*`,
 * `E2B_*`. `ANONA_API_KEY` counts only with a compute key. An `E2B_*` variable
 * holding `applyEnv`'s copy reports the variable it was copied from.
 */
export function resolveSetting(
  setting: keyof AnonaDefaults,
  explicit?: AnonaDefaults,
  e: Env = env(),
): [string | undefined, string | undefined] {
  if (explicit?.[setting]) return [explicit[setting], "option"];
  const e2b = E2B_NAMES[setting];
  if (source(e2b, e) === "code") return [e[e2b], "code"];
  for (const n of ENV_SOURCES[setting]) {
    const v = n === "ANONA_API_KEY" ? computeKey(e[n]) : e[n];
    if (v) return [v, n === e2b ? source(n, e) : n];
  }
  return [undefined, undefined];
}

/**
 * Connection options resolved for Anona: each setting from `resolveSetting`
 * (since 0.6.0 the Anona names beat `E2B_*`), passed explicitly so an `E2B_*`
 * variable e2b reads itself cannot beat it.
 * Warns once (`AnonaConfigWarning`) when a setting's variables disagree, unless
 * `explicit` (the call's own options) sets it. A `domain` in `explicit` without
 * an `apiUrl` sets `apiUrl` to `https://api.<domain>`, ahead of any API URL
 * variable.
 *
 * Throws `AnonaCredentialError` when an Anona key from the environment would go
 * to a host that only an `E2B_*` variable chose (see `credentialRefusal`).
 */
export function anonaDefaults(e: Env = env(), explicit?: ExplicitOpts): AnonaDefaults {
  // Before anything else: an Anona key must not go to a host only E2B_* chose.
  guardCredentials(e, explicit);
  // A domain passed without an API URL decides the URL as well, ahead of any API URL variable.
  const derived = domainApiUrl(explicit, e);
  emitPending(envConflicts(e, derived ? { ...explicit, apiUrl: derived } : explicit));
  const out: AnonaDefaults = {};
  const [key] = resolveSetting("apiKey", explicit, e);
  if (key) out.apiKey = key;
  out.domain = resolveSetting("domain", explicit, e)[0] || DEFAULT_DOMAIN;
  const [url, decidedBy] = resolveApiUrl(e, { ...explicit, apiUrl: explicit?.apiUrl || derived }, []);
  if (decidedBy !== "default" && decidedBy !== "E2B_DEBUG") out.apiUrl = url;
  return out;
}

/**
 * Write each setting's value to its `E2B_*` name and default `E2B_DOMAIN`. The
 * value is `configure()`'s, else the first set of `ANONA_COMPUTE_*`, `ANONA_*`
 * and `E2B_*`, so an Anona variable overwrites a different `E2B_*` one (since
 * 0.6.0). `ANONA_API_KEY` counts only when it holds a compute key. Warns once
 * (`AnonaConfigWarning`) when a setting's variables disagree.
 */
export function applyEnv(e: Env = env()): void {
  // Copying an Anona key into E2B_API_KEY hands it to the stock E2B SDK, which
  // would then send it wherever E2B_DOMAIN / E2B_API_URL point: refuse first,
  // as configure() does.
  guardCredentials(e);
  // Named as the variables were before copying, emitted after it.
  const pending = envConflicts(e);
  const isProcessEnv = typeof process !== "undefined" && e === process.env;
  for (const [setting, dst] of Object.entries(E2B_NAMES) as [keyof AnonaDefaults, string][]) {
    const [value, src] = resolveSetting(setting, undefined, e);
    if (!value || !src || e[dst] === value) continue;
    e[dst] = value;
    if (isProcessEnv && src.startsWith("ANONA_")) copied.set(dst, { from: src, value });
  }
  if (!e.E2B_DOMAIN) e.E2B_DOMAIN = DEFAULT_DOMAIN;
  emitPending(pending);
}

export interface ConfigureOpts extends CapacityWaitOpts {
  apiKey?: string;
  domain?: string;
  apiUrl?: string;
  debug?: boolean;
}

/**
 * Point the stock E2B SDK (and the Anona extras) at Anona Compute by setting
 * the `E2B_*` variables of this process. A `domain` without an `apiUrl` also
 * sets `E2B_API_URL` to `https://api.<domain>`, so an API URL in the
 * environment cannot override it.
 *
 * `waitForCapacityMs` (`0` turns it off) and `onCapacityWait` set the default
 * capacity wait of `Sandbox.create` and `Sandbox.connect` in this process; an
 * option passed to the call wins.
 */
export function configure(opts: ConfigureOpts = {}): void {
  setCapacityWaitDefaults(opts);
  const e = env();
  // An option decides its setting, so the variables it overrides are not a conflict.
  // An empty string does not: E2B reads the variable instead.
  // A domain without an API URL decides the URL too, so an API URL left in the
  // environment does not override it.
  const derived = domainApiUrl(opts, e);
  for (const k of ["apiKey", "domain", "apiUrl"] as const) if (opts[k]) settled.add(k);
  if (derived) settled.add("apiUrl");
  const written: Record<string, string> = {};
  if (opts.apiKey !== undefined) written.E2B_API_KEY = opts.apiKey;
  if (opts.domain !== undefined) written.E2B_DOMAIN = opts.domain;
  if (opts.apiUrl !== undefined) written.E2B_API_URL = opts.apiUrl;
  else if (derived) written.E2B_API_URL = derived;
  if (opts.debug !== undefined) written.E2B_DEBUG = opts.debug ? "true" : "false";
  const isProcessEnv = typeof process !== "undefined" && e === process.env;
  for (const [name, value] of Object.entries(written)) {
    e[name] = value;
    if (isProcessEnv) configured.set(name, value);
  }
  // configure() hands the key to the stock E2B SDK through E2B_API_KEY, so the
  // guard runs here as well as before each request of this package. It cannot
  // cover what happens later: an E2B_* host variable set after this call is read
  // by the stock SDK alone, with the key already copied.
  guardCredentials(e);
  applyEnv(e);
}

// --- Credential guard ---------------------------------------------------------
//
// An Anona-named key (ANONA_API_KEY holding a compute key, or
// ANONA_COMPUTE_API_KEY) is never sent to a host that only an E2B_* variable
// chose: E2B_DOMAIN, E2B_API_URL, E2B_SANDBOX_URL or E2B_DEBUG may point at another
// provider, which would then receive the Anona key. The anona-compute CLI
// refuses the same way. A key passed in code, E2B_API_KEY, and a host from an
// option or an ANONA_* variable are all left alone.

/** Hosts an Anona-named key may reach through an `E2B_*` variable (over https, default port). */
export const ANONA_HOSTS = ["compute.anonalabs.com", "api.compute.anonalabs.com"] as const;

// E2B_DEBUG chooses a host too: in debug mode E2B sends API calls to http://localhost:3000.
const E2B_HOST_VARS = ["E2B_DOMAIN", "E2B_API_URL", "E2B_SANDBOX_URL", "E2B_DEBUG"] as const;

/**
 * An Anona API key would have gone to a host that only an `E2B_*` variable
 * chose. Thrown before any request is made. Extends e2b's `AuthenticationError`.
 */
export class AnonaCredentialError extends AuthenticationError {
  constructor(message: string) {
    super(message);
    this.name = "AnonaCredentialError";
  }
}

/**
 * `[normalised scheme://host[:port], host for display]` of `url`: lowercased,
 * with whitespace, trailing slashes and the host's trailing dot removed and the
 * scheme's default port dropped. Userinfo is kept in the first form, so a URL
 * that carries any never equals a plain host.
 */
function origin(url: string): [string, string | undefined] {
  const raw = url.trim().replace(/\/+$/, "").trim();
  let u: URL;
  try {
    u = new URL(raw);
  } catch {
    return [raw.toLowerCase(), undefined];
  }
  const host = u.hostname.toLowerCase().replace(/\.$/, "");
  const hostport = host + (u.port ? `:${u.port}` : "");
  const authority = (raw.split("//")[1] ?? "").split(/[/?#]/)[0] ?? "";
  const userinfo = authority.includes("@") ? `${authority.slice(0, authority.lastIndexOf("@")).toLowerCase()}@` : "";
  return [`${u.protocol}//${userinfo}${hostport}`, hostport || undefined];
}

function isAnona(url: string): boolean {
  return ANONA_HOSTS.some((h) => origin(url)[0] === `https://${h}`);
}

/**
 * Who set `e[name]`: "code" (`configure()`), the `ANONA_*` name `applyEnv`
 * copied it from, or `name` itself (the user). Undefined if unset.
 */
function source(name: string, e: Env): string | undefined {
  const value = e[name];
  if (!value) return undefined;
  if (typeof process !== "undefined" && e === process.env) {
    if (configured.get(name) === value) return "code";
    const copy = copied.get(name);
    if (copy && copy.value === value) return copy.from;
  }
  return name;
}

/**
 * The Anona variable the request's key comes from, or undefined when the key
 * was passed in code, comes from `E2B_API_KEY`, or there is none.
 */
function anonaKeyName(e: Env, explicit?: ExplicitOpts): string | undefined {
  const [, src] = resolveSetting("apiKey", explicit, e);
  return src?.startsWith("ANONA_") ? src : undefined;
}

/** `[API URL, what decided it]` as this SDK and E2B resolve it, with the variables in `hidden` treated as unset. */
function resolveApiUrl(e: Env, explicit: ExplicitOpts | undefined, hidden: readonly string[]): [string, string] {
  const get = (n: string) => (hidden.includes(n) ? undefined : e[n] || undefined);
  const first = (setting: "apiUrl" | "domain"): [string | undefined, string] => {
    const e2b = E2B_NAMES[setting];
    if (!hidden.includes(e2b) && source(e2b, e) === "code") return [e[e2b], "code"];
    for (const n of ENV_SOURCES[setting]) {
      const v = get(n);
      if (v) return [v, n === e2b ? (source(n, e) ?? n) : n];
    }
    return [undefined, ""];
  };
  if (explicit?.apiUrl) return [explicit.apiUrl, "option"];
  const debug = explicit?.debug ?? (get("E2B_DEBUG") || "false").toLowerCase() === "true";
  if (explicit?.domain && !debug) return [`https://api.${explicit.domain}`, "option"];
  const [url, urlBy] = first("apiUrl");
  if (url) return [url, urlBy];
  if (debug) return ["http://localhost:3000", "E2B_DEBUG"];
  if (explicit?.domain) return [`https://api.${explicit.domain}`, "option"];
  const [domain, domainBy] = first("domain");
  if (domain) return [`https://api.${domain.trim()}`, domainBy];
  return [DEFAULT_API_URL, "default"];
}

/** `[API URL, what decided it]` for a request: "option", "code", the variable, "E2B_DEBUG" or "default". Resolves; sends nothing. */
export function resolvedApiUrl(e: Env = env(), explicit?: ExplicitOpts): [string, string] {
  return resolveApiUrl(e, explicit, []);
}

function refusal(variable: string, host: string | undefined, keyName: string): string {
  const where = host ? `points at ${host}` : "is set";
  return (
    `anona-compute: ${variable} ${where}, which may be another provider's host; refusing to send ` +
    `${keyName} there. Use E2B_API_KEY (and unset ${keyName}) for that host, unset ${variable}, or use ANONA_COMPUTE_DOMAIN ` +
    "to point at another Anona Compute host."
  );
}

/**
 * The refusal message when a request would send an Anona key to a host that
 * only an `E2B_*` variable chose, else undefined. Resolves; sends nothing.
 */
export function credentialRefusal(e: Env = env(), explicit?: ExplicitOpts): string | undefined {
  const keyName = anonaKeyName(e, explicit);
  if (keyName === undefined) return undefined;
  // The E2B_* host variables the user set (not configure()'s or applyEnv's copies).
  const userVars = E2B_HOST_VARS.filter((n) => source(n, e) === n);
  const [full, decidedBy] = resolveApiUrl(e, explicit, []);
  const [hidden] = resolveApiUrl(e, explicit, userVars);
  if ((userVars as readonly string[]).includes(decidedBy) && origin(full)[0] !== origin(hidden)[0] && !isAnona(full)) {
    return refusal(decidedBy, origin(full)[1], keyName);
  }
  const sandboxUrl = e.E2B_SANDBOX_URL;
  if (!explicit?.sandboxUrl && sandboxUrl && userVars.includes("E2B_SANDBOX_URL") && !isAnona(sandboxUrl)) {
    return refusal("E2B_SANDBOX_URL", origin(sandboxUrl)[1], keyName);
  }
  return undefined;
}

/**
 * Throw `AnonaCredentialError` if a request would send an Anona key to a host
 * that only an `E2B_*` variable chose. Called before any request.
 */
export function guardCredentials(e: Env = env(), explicit?: ExplicitOpts): void {
  const message = credentialRefusal(e, explicit);
  if (message !== undefined) throw new AnonaCredentialError(message);
}
