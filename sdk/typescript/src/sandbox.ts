import {
  ConnectionConfig,
  type ConnectionOpts,
  Sandbox as E2BSandbox,
  type SandboxApiOpts,
  type SandboxConnectOpts,
  type SandboxForkOpts,
  type SandboxListOpts,
  type SandboxNetworkUpdate,
  type SandboxOpts,
  type SandboxPauseOpts,
  type SnapshotListOpts,
} from "e2b";

import {
  type PreviewLink,
  type PreviewLinkOpts,
  type SandboxAccess,
  TTL_ALIASES,
  createPreviewLink,
  getAccess,
  rename,
  revokePreviewLinks,
  setPortPublic,
} from "./access.js";
import { withAnonaAuthError } from "./auth.js";
import { type CapacityWaitOpts, withCapacityWait } from "./capacity.js";
import { type ExplicitOpts, anonaDefaults } from "./config.js";
import { Help, type AskForHelpOpts, type HelpRequest } from "./help.js";
import { checkConnect, checkCreate, checkFork, checkKill, checkList, checkListSnapshots, checkPause, checkSetTimeout, E2B_KEYS, requireKnown, CONNECTION_KEYS } from "./guard.js";
import type { RequestOpts } from "./http.js";
import { IdlePause } from "./idle.js";
import { Live } from "./live.js";
import { type AnonaNetworkUpdate, checkNetworkUpdate, putIngress } from "./network.js";
import { type RollbackOpts, type RollbackResult, rollback } from "./rollback.js";
import { Ssh } from "./ssh.js";
import { TAILSCALE_METADATA_KEY, withTailscale } from "./tailscale.js";
import { wireTimeoutMs, withWireTimeout } from "./timeout.js";

/** `Sandbox.create` options: e2b's, plus the capacity wait and `tailscale`. */
export type AnonaSandboxOpts = SandboxOpts &
  CapacityWaitOpts & {
    /** Join the sandbox to the team's tailnet (Tailscale must be connected for the team). Same as `withTailscale`. */
    tailscale?: boolean;
  };
/** `Sandbox.connect` options: e2b's, plus the capacity wait. */
export type AnonaSandboxConnectOpts = SandboxConnectOpts & CapacityWaitOpts;

/** `tailscale: true` rides in the create metadata, as `withTailscale` puts it; `false` takes it out again. */
function applyTailscale(opts?: AnonaSandboxOpts): AnonaSandboxOpts | undefined {
  if (!opts || opts.tailscale === undefined) return opts;
  const { tailscale: on, ...rest } = opts;
  if (on) return withTailscale(rest);
  if (rest.metadata?.[TAILSCALE_METADATA_KEY] === undefined) return rest;
  const { [TAILSCALE_METADATA_KEY]: _, ...metadata } = rest.metadata;
  return { ...rest, metadata };
}

type CreateResponse = Awaited<ReturnType<(typeof E2BSandbox)["createSandbox"]>>;
type ForkResponse = Awaited<ReturnType<(typeof E2BSandbox)["forkSandbox"]>>;

/** On options `resolveOpts` returned: the keys the Anona defaults filled in. */
const FILLED = Symbol("anona.filledDefaults");

/**
 * The stock e2b `Sandbox` with Anona defaults, plus `live`, `ssh`,
 * `idlePause`, preview links, public ports and `rename`. `create` and `connect` wait for capacity: while the fleet is
 * full they retry a `503` marked `Should-Retry: true` after its `Retry-After`,
 * for up to `waitForCapacityMs` (10 minutes by default, `0` turns it off).
 *
 * A `timeoutMs` of `-1` (on `create`, `connect`, `fork` and `setTimeout`) means
 * no deadline, where the team has no maximum lifetime; see `./timeout.ts`.
 */
export class Sandbox extends E2BSandbox {
  protected static override resolveOpts<T extends ConnectionOpts>(opts?: T): T | undefined {
    const resolved = super.resolveOpts(opts) ?? ({} as T);
    // e2b passes options it already resolved back through here: Sandbox.create
    // resolves the caller's options, then calls createSandbox with the result,
    // which resolves them again (connect -> connectSandbox the same way). The keys
    // the defaults filled in on the first pass are not the caller's, so they must
    // not count as options on the second: a filled-in domain would derive
    // https://api.<domain> and override E2B_API_URL, and the credential guard
    // would take it for a domain option.
    //
    // So the marker has to survive that round trip. It is an enumerable symbol
    // key, which e2b's object spread copies (Object.entries and JSON ignore it,
    // so it never reaches a request). If a future e2b rebuilt the options key by
    // key, the marker would be lost and the bug would come back silently: the
    // test "E2B_API_URL survives e2b resolving the options twice" in
    // test/domain-api-url.test.ts, and the allowed E2B_API_URL cases in
    // test/credential-guard.test.ts, fail if that happens. It is read from the
    // input as well, because super.resolveOpts merges bound options by entries
    // and drops symbols.
    const filled = ((opts as Record<symbol, unknown> | undefined)?.[FILLED] ??
      (resolved as Record<symbol, unknown>)[FILLED]) as string[] | undefined;
    const explicit: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(resolved)) if (v !== undefined && !filled?.includes(k)) explicit[k] = v;
    const defaults = anonaDefaults(undefined, explicit as ExplicitOpts);
    const merged: Record<string | symbol, unknown> = { ...defaults, ...explicit };
    merged[FILLED] = Object.keys(defaults).filter((k) => explicit[k] === undefined);
    return merged as T;
  }

  /**
   * Create a sandbox (e2b's `Sandbox.create`). An unknown key of `network` or `lifecycle`, or a misspelled
   * `lifecycle`, throws `InvalidArgumentError` before any request (see the README for untested e2b versions). While the fleet is full the
   * create waits and tries again, for up to `waitForCapacityMs`, calling
   * `onCapacityWait` before each wait; `signal` cancels the wait.
   */
  static override create<S extends typeof E2BSandbox>(this: S, opts?: AnonaSandboxOpts): Promise<InstanceType<S>>;
  static override create<S extends typeof E2BSandbox>(
    this: S,
    template: string,
    opts?: AnonaSandboxOpts,
  ): Promise<InstanceType<S>>;
  static override async create(templateOrOpts?: string | AnonaSandboxOpts, opts?: AnonaSandboxOpts) {
    checkCreate(typeof templateOrOpts === "string" ? opts : templateOrOpts);
    return typeof templateOrOpts === "string"
      ? super.create(templateOrOpts, applyTailscale(opts))
      : super.create(applyTailscale(templateOrOpts));
  }

  /** Connect to a sandbox, resuming it if paused (e2b's `Sandbox.connect`), with the capacity wait. */
  static override connect<S extends typeof E2BSandbox>(
    this: S,
    sandboxId: string,
    opts?: AnonaSandboxConnectOpts,
  ): Promise<InstanceType<S>> {
    checkConnect(opts);
    return super.connect(sandboxId, opts) as Promise<InstanceType<S>>;
  }

  /** Connect to this sandbox, resuming it if paused, with the capacity wait. */
  override async connect(opts?: AnonaSandboxConnectOpts): Promise<this> {
    checkConnect(opts);
    const wired = withWireTimeout(opts);
    return withAnonaAuthError(this.connectionConfig.domain, () =>
      withCapacityWait("sandbox connect", wired, () => super.connect(wired)),
    );
  }

  /**
   * e2b's `fork`. A fork has the settings of the sandbox it copies: `network` or `allowInternetAccess` throws
   * `InvalidArgumentError` before any request, and any other option it does not take is ignored with a warning.
   * The instance form comes through here too.
   */
  static override async fork<S extends typeof E2BSandbox>(
    this: S,
    sandboxId: string,
    opts?: SandboxForkOpts,
  ): Promise<Array<InstanceType<S> | Error>> {
    checkFork(opts);
    return super.fork(sandboxId, opts) as Promise<Array<InstanceType<S> | Error>>;
  }

  /** e2b's `pause`; an option it does not take is ignored with a warning. */
  override async pause(opts?: SandboxPauseOpts): Promise<boolean> {
    checkPause(opts);
    return super.pause(opts);
  }

  static override async pause(sandboxId: string, opts?: SandboxPauseOpts): Promise<boolean> {
    checkPause(opts);
    return super.pause(sandboxId, opts);
  }

  override async betaPause(opts?: SandboxPauseOpts): Promise<boolean> {
    checkPause(opts);
    return super.betaPause(opts);
  }

  /** e2b's `kill`; an option it does not take throws `InvalidArgumentError`, a misspelled connection option warns. */
  override async kill(opts?: Pick<SandboxOpts, "requestTimeoutMs" | "signal">): Promise<boolean> {
    checkKill(opts);
    return super.kill(opts);
  }

  static override async kill(sandboxId: string, opts?: SandboxApiOpts): Promise<boolean> {
    // e2b's create kills a sandbox of a too old template with the create's resolved options.
    if (!(opts as Record<symbol, unknown> | undefined)?.[FILLED]) checkKill(opts);
    return super.kill(sandboxId, opts);
  }

  /** e2b's `list`; a filter outside `query` throws `InvalidArgumentError`, any other key it does not take warns. */
  static override list(opts?: SandboxListOpts) {
    checkList(opts);
    return super.list(opts);
  }

  override listSnapshots(opts?: Omit<SnapshotListOpts, "sandboxId">) {
    checkListSnapshots(opts, E2B_KEYS.SnapshotListOpts.filter((k) => k !== "sandboxId"));
    return super.listSnapshots(opts);
  }

  static override listSnapshots(opts?: SnapshotListOpts) {
    checkListSnapshots(opts);
    return super.listSnapshots(opts);
  }

  /**
   * Set this sandbox's timeout (e2b's `setTimeout`); `-1` means no deadline. An option it does not take throws
   * `InvalidArgumentError`, a misspelled connection option warns.
   */
  override async setTimeout(timeoutMs: number, opts?: Pick<SandboxOpts, "requestTimeoutMs" | "signal">): Promise<void> {
    checkSetTimeout(opts);
    return super.setTimeout(wireTimeoutMs(timeoutMs), opts);
  }

  /** Set a sandbox's timeout (e2b's `Sandbox.setTimeout`); `-1` means no deadline. */
  static override async setTimeout(sandboxId: string, timeoutMs: number, opts?: SandboxApiOpts): Promise<void> {
    checkSetTimeout(opts);
    return super.setTimeout(sandboxId, wireTimeoutMs(timeoutMs), opts);
  }

  protected static override async createSandbox(
    template: string,
    timeoutMs?: number,
    opts?: AnonaSandboxOpts,
  ): Promise<CreateResponse> {
    const wired = wireTimeoutMs(timeoutMs);
    return withAnonaAuthError(new ConnectionConfig(this.resolveOpts(opts)).domain, () =>
      withCapacityWait("sandbox create", opts, () => super.createSandbox(template, wired, opts)),
    );
  }

  protected static override async connectSandbox(sandboxId: string, opts?: AnonaSandboxConnectOpts): Promise<CreateResponse> {
    const wired = withWireTimeout(opts);
    return withAnonaAuthError(new ConnectionConfig(this.resolveOpts(wired)).domain, () =>
      withCapacityWait("sandbox connect", wired, () => super.connectSandbox(sandboxId, wired)),
    );
  }

  protected static override async forkSandbox(
    sandboxId: string,
    timeoutMs?: number,
    count?: number,
    opts?: SandboxApiOpts,
  ): Promise<ForkResponse> {
    return super.forkSandbox(sandboxId, wireTimeoutMs(timeoutMs), count, opts);
  }

  /** Live view: `token()`, `url()`, `revokeAll()`. */
  get live(): Live {
    return new Live(this.sandboxId, this.connectionConfig);
  }

  /** SSH: `certificate(publicKey)` and `config()`. */
  get ssh(): Ssh {
    return new Ssh(this.sandboxId, this.connectionConfig);
  }

  /**
   * Idle pause: `get()`, `set(minutes)`, `off()`.
   *
   * Pauses the sandbox once nothing has used it for that long. Different from
   * E2B's `onTimeout`, which acts when the deadline runs out.
   */
  get idlePause(): IdlePause {
    return new IdlePause(this.sandboxId, this.connectionConfig);
  }

  /** Help requests from outside: `request()`, `get()`, `done()`, `ask()`. */
  get help(): Help {
    return new Help(this.sandboxId, this.connectionConfig);
  }

  /**
   * Ask a person for help on this sandbox and wait until they mark it done (`status: "done"`) or
   * `timeoutSeconds` pass. With your API key, from your own code; for the agent inside the sandbox use
   * `askForHelp` from the package, which needs no key.
   */
  askForHelp(opts: AskForHelpOpts): Promise<HelpRequest> {
    return this.help.ask(opts);
  }

  /**
   * Put this running sandbox back to `snapshotId` (an ID or name of a snapshot taken of it), in place.
   * The sandbox keeps its ID, preview URLs, network rules, metadata and deadline; its memory and disk
   * become the snapshot's. Files written since are gone and open commands are disconnected. If it fails
   * partway, the error names a snapshot of the state from just before, which is kept.
   */
  rollback(snapshotId: string, opts?: RollbackOpts): Promise<RollbackResult> {
    return rollback(this.connectionConfig, this.sandboxId, snapshotId, opts);
  }

  /** `rollback` by sandbox ID, without connecting to the sandbox first. */
  static rollbackSandbox(
    sandboxId: string,
    snapshotId: string,
    opts?: ConnectionOpts & RollbackOpts,
  ): Promise<RollbackResult> {
    const { requestTimeoutMs, signal, ...conn } = opts ?? {};
    return rollback(new ConnectionConfig(this.resolveOpts(conn)), sandboxId, snapshotId, { requestTimeoutMs, signal });
  }

  /**
   * A signed link that lets anyone open `port` of this sandbox for `ttl` seconds (60 to 86400, default
   * 3600), on every plan. On a sandbox whose ports are private, the first visit trades the link for a
   * cookie and redirects, so open it in a browser or with a client that keeps cookies.
   * `revokePreviewLinks()` ends it early.
   */
  createPreviewLink(port: number, opts?: PreviewLinkOpts): Promise<PreviewLink> {
    return createPreviewLink(this.connectionConfig, this.sandboxId, port, opts);
  }

  /** `createPreviewLink` by sandbox ID, without connecting to the sandbox first. */
  static createSandboxPreviewLink(
    sandboxId: string,
    port: number,
    opts?: ConnectionOpts & PreviewLinkOpts,
  ): Promise<PreviewLink> {
    requireKnown("createSandboxPreviewLink", opts, ["ttl", ...CONNECTION_KEYS], TTL_ALIASES);
    const { ttl, ...conn } = opts ?? {};
    return createPreviewLink(new ConnectionConfig(this.resolveOpts(conn)), sandboxId, port, { ttl, signal: conn.signal });
  }

  /** End every preview link and every live-view token of this sandbox, within a second. */
  revokePreviewLinks(opts?: RequestOpts): Promise<void> {
    return revokePreviewLinks(this.connectionConfig, this.sandboxId, opts);
  }

  /** `revokePreviewLinks` by sandbox ID. */
  static revokeSandboxPreviewLinks(sandboxId: string, opts?: ConnectionOpts): Promise<void> {
    return revokePreviewLinks(new ConnectionConfig(this.resolveOpts(opts)), sandboxId, opts);
  }

  /**
   * e2b's `updateNetwork`, which also takes `allowPublicTraffic` and `maskRequestHost`.
   * `{ allowPublicTraffic: false }` makes a public sandbox private and leaves the outbound policy as it is;
   * send those two settings in their own call, without egress fields. Any other update replaces the whole
   * outbound policy, as in the stock SDK. A key it does not know throws `InvalidArgumentError` before any
   * request, where the stock SDK drops it and sends the rest.
   */
  override async updateNetwork(network: AnonaNetworkUpdate, opts?: Pick<SandboxOpts, "requestTimeoutMs" | "signal">): Promise<void> {
    if (checkNetworkUpdate(network)) return putIngress(this.connectionConfig, this.sandboxId, network, opts);
    return super.updateNetwork(network as SandboxNetworkUpdate, opts);
  }

  /** `updateNetwork` by sandbox ID. */
  static override async updateNetwork(sandboxId: string, network: AnonaNetworkUpdate, opts?: SandboxApiOpts): Promise<void> {
    if (checkNetworkUpdate(network)) return putIngress(new ConnectionConfig(this.resolveOpts(opts)), sandboxId, network, opts);
    return super.updateNetwork(sandboxId, network as SandboxNetworkUpdate, opts);
  }

  /** This sandbox's sharing settings: `allowPublicTraffic` and the list of `publicPorts`. */
  getAccess(opts?: RequestOpts): Promise<SandboxAccess> {
    return getAccess(this.connectionConfig, this.sandboxId, opts);
  }

  /** `getAccess` by sandbox ID. */
  static getSandboxAccess(sandboxId: string, opts?: ConnectionOpts): Promise<SandboxAccess> {
    return getAccess(new ConnectionConfig(this.resolveOpts(opts)), sandboxId, opts);
  }

  /**
   * Let anyone open `port` of this sandbox, with no link or token. Paid plans only: on Free it is
   * refused with `403` `public_ports_paid_only`. With an API key it also needs the `sandboxes:network`
   * scope, or it is refused with `403` `network_scope_required`. Up to 64 public ports.
   */
  makePortPublic(port: number, opts?: RequestOpts): Promise<SandboxAccess> {
    return setPortPublic(this.connectionConfig, this.sandboxId, port, true, opts);
  }

  /** `makePortPublic` by sandbox ID. */
  static makeSandboxPortPublic(sandboxId: string, port: number, opts?: ConnectionOpts): Promise<SandboxAccess> {
    return setPortPublic(new ConnectionConfig(this.resolveOpts(opts)), sandboxId, port, true, opts);
  }

  /**
   * Take `port` off this sandbox's public list. Allowed on every plan. A sandbox created with public
   * traffic allowed (the paid-plan default) stays open on every port; check `allowPublicTraffic` in the
   * returned settings.
   */
  makePortPrivate(port: number, opts?: RequestOpts): Promise<SandboxAccess> {
    return setPortPublic(this.connectionConfig, this.sandboxId, port, false, opts);
  }

  /** `makePortPrivate` by sandbox ID. */
  static makeSandboxPortPrivate(sandboxId: string, port: number, opts?: ConnectionOpts): Promise<SandboxAccess> {
    return setPortPublic(new ConnectionConfig(this.resolveOpts(opts)), sandboxId, port, false, opts);
  }

  /**
   * Give this sandbox a human name: 1 to 64 letters, digits, spaces, dots, dashes or underscores,
   * starting with a letter or digit. `""` removes the name. Resolves to the name stored. The name is
   * the `name` metadata key; the sandbox ID stays the identifier.
   */
  rename(name: string, opts?: RequestOpts): Promise<string> {
    return rename(this.connectionConfig, this.sandboxId, name, opts);
  }

  /** `rename` by sandbox ID. */
  static renameSandbox(sandboxId: string, name: string, opts?: ConnectionOpts): Promise<string> {
    return rename(new ConnectionConfig(this.resolveOpts(opts)), sandboxId, name, opts);
  }

  /** Resolved connection options (for diagnostics and tests). */
  static connectionDefaults(opts?: ConnectionOpts): ConnectionOpts | undefined {
    return this.resolveOpts(opts);
  }
}
