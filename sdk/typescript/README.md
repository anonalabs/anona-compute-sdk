# @anona-labs/compute-sdk

Optional extras for Anona Compute on top of the stock `e2b` package (peer dependency `e2b ^2.61.0`).
The stock SDK works on its own with `E2B_DOMAIN=compute.anonalabs.com` and `E2B_API_KEY` (an `ac_` API key from https://compute.anonalabs.com).

```sh
npm install @anona-labs/compute-sdk e2b
```

```ts
import { Sandbox, configure, withSize } from "@anona-labs/compute-sdk";

configure({ apiKey: "ac_..." });            // or ANONA_API_KEY / E2B_API_KEY
const sbx = await Sandbox.create("python", withSize("large"));  // subclass of e2b Sandbox

const url = await sbx.live.url({ mode: "dom" });
const tok = await sbx.live.token({ scope: "control", channels: ["pty"], ttl: 120 });
await sbx.live.revokeAll();

const cert = await sbx.ssh.certificate(publicKeyText);
console.log(sbx.ssh.config({ identityFile: "~/.ssh/anona_ed25519" }));
```

Share a port and name the sandbox:

```ts
const link = await sbx.createPreviewLink(3000, { ttl: 900 });  // anyone with link.url can open port 3000 for 15 min
await sbx.revokePreviewLinks();                                // ends every link and live-view token

await sbx.makePortPublic(8080);                 // paid plans; Free answers 403 public_ports_paid_only
console.log((await sbx.getAccess()).publicPorts);  // [8080]
await sbx.makePortPrivate(8080);

await sbx.rename("nightly-eval");               // "" removes the name

// The same by sandbox ID, without connecting first:
await Sandbox.createSandboxPreviewLink(sandboxId, 3000);
await Sandbox.renameSandbox(sandboxId, "nightly-eval");
```

`makePortPrivate` only takes the port off the public list: a sandbox created with public traffic allowed
(the paid-plan default) stays open on every port, which `getAccess()`'s `allowPublicTraffic` shows. The other
static forms are `revokeSandboxPreviewLinks`, `getSandboxAccess`, `makeSandboxPortPublic` and `makeSandboxPortPrivate`.

Sizes: `small` (1 vCPU, 2 GiB, 10 GiB disk), `medium` (2, 4 GiB, 20 GiB), `large` (4, 8 GiB, 40 GiB), `xl` (8, 16 GiB, 80 GiB); without one a sandbox runs at the smallest size its template allows.

Capacity: when every host is full the API answers `503` with `Should-Retry: true` while it starts
another. `Sandbox.create`, `Sandbox.connect` and `fork` then wait and retry after each `Retry-After` (held
between 1 and 30 s) for up to 10 minutes: `{ waitForCapacityMs, onCapacityWait }` per call or in
`configure()`, or `ANONA_COMPUTE_CAPACITY_WAIT`; `0` turns it off. Other errors, plan limits
included, are thrown at once. On Node only (it reads the response headers from Node's diagnostics channels). A fork waits 2 minutes by default instead: a copy can only start on the
server its source runs on, so only another sandbox there ending makes room. When the wait runs out
the last `503` is thrown; nothing was forked, and the source is untouched and still running.
`create` and `fork` send an `Idempotency-Key` for you (your own is kept), so a
retry cannot make a second sandbox, and they also retry any other answer marked `Should-Retry: true`.

Timeouts: `pause`, `connect` (which resumes), `create` and `fork` get a request timeout of 5 minutes unless
you set `requestTimeoutMs` (other calls keep 60 s). On Node a response cannot be awaited for longer than
5 minutes, whatever you set. If the connection of a `pause` or `connect` is cut, the SDK reads the sandbox's state for up to
30 s and succeeds if the sandbox is paused or running. A pause is never sent again; a `connect` that did take
effect is sent once more, for the `trafficAccessToken` that ports of a private sandbox need. If that fails too,
the sandbox is returned without the token; connect again for it.

Errors: a plan limit and a rate limit both can be `429`, but only one is fixed by waiting.

```ts
import { PlanLimitError, RateLimitedError, Sandbox } from "@anona-labs/compute-sdk";

try {
  await Sandbox.create("python");
} catch (e) {
  if (e instanceof PlanLimitError) {
    // waiting won't help: stop something or upgrade
    console.log(e.limitName, e.current, "of", e.limit, "on", e.plan, e.requestId);
  } else if (e instanceof RateLimitedError) {
    // too many requests: retry after e.retryAfter seconds
  } else throw e;
}
```

Both carry `errorCode`, `limitName`, `limit`, `current`, `plan`, `status`, `requestId` and
`retryAfter` (seconds; `undefined` for a plan limit). A plan limit is `429` for
`concurrent_sandboxes`, `concurrent_vcpu` and `concurrent_at_max_size`, and `403` for every other
limit. Each error still extends the e2b error thrown before (`RateLimitError` for a `429`,
`SandboxError` or `AuthenticationError` for a `403`), so existing checks keep working. On
`Sandbox.create` and `connect` the details come from the response body, read on Node through the
same diagnostics channels; the Anona-only calls (`live`, `ssh`, `idlePause`, `help`) always have them.

Environment mapping: `ANONA_API_KEY` → `E2B_API_KEY`, `ANONA_DOMAIN` → `E2B_DOMAIN`
(default `compute.anonalabs.com`), `ANONA_API_URL` → `E2B_API_URL`, and the same for the
`anona-compute` CLI's names (`ANONA_COMPUTE_API_KEY`, `ANONA_COMPUTE_DOMAIN`, `ANONA_COMPUTE_API_URL`).
Since 0.6.0 each setting is read in the same order as the CLI: an argument, then `ANONA_COMPUTE_*`,
then `ANONA_*`, then `E2B_*`. (Up to 0.5.x, `E2B_*` came first.) `ANONA_API_KEY` counts only when it holds
an `ac_` or `e2b_` key, so an Anona Memory key there is skipped.
When two variables for one setting hold different values, the SDK emits a process warning of type `AnonaConfigWarning` once,
naming the variable it uses. Set only one of them. To keep the old order, unset the `ANONA_*` names
or pass the key and domain in code.
A `domain` argument also decides the API URL (`https://api.<domain>`), ahead of any API URL variable;
an explicit API URL argument still wins over it.
An Anona key (`ANONA_API_KEY` or `ANONA_COMPUTE_API_KEY`) is never sent to a host that only
`E2B_DOMAIN`, `E2B_API_URL`, `E2B_SANDBOX_URL` or `E2B_DEBUG` chose, unless that host is `compute.anonalabs.com`:
the request throws `AnonaCredentialError` before anything is sent. The message names what to change: put the
other provider's key in `E2B_API_KEY` and unset the Anona key variables, or set the `ANONA_COMPUTE_*` variable that
outranks the one that chose the host (`ANONA_COMPUTE_API_URL` against `E2B_API_URL`, `ANONA_COMPUTE_DOMAIN` against
`E2B_DOMAIN`), or pass a `domain` option.
The reverse is refused too: a key from `E2B_API_KEY` is not sent to a host an `ANONA_*` variable chose while your own
`E2B_DOMAIN`, `E2B_API_URL` or `E2B_SANDBOX_URL` points at a different host that is not `compute.anonalabs.com`,
because that key belongs to that host. `E2B_API_KEY` with an `ANONA_*` host and no such variable is fine.
An empty or whitespace-only variable counts as unset.
`configure()` checks both, then copies the key into `E2B_API_KEY` for the stock E2B SDK. It refuses, before changing
anything, when an Anona key and a different `E2B_API_KEY` are both set: the copy would replace your `E2B_API_KEY` for
the whole process and every child process. Keep one of them, or pass `apiKey` to `configure()`. The same key in both is fine.
That copy is not guarded: an `E2B_*` host variable set after the call is read by the stock SDK alone.

Development: `pnpm --filter @anona-labs/compute-sdk test` (fake gateway), `pnpm --filter @anona-labs/compute-sdk test:it`
(needs `GATEWAY_URL` and `GATEWAY_API_KEY`). The tests pin the oldest supported `e2b` (2.61.0); `sdk/latest-e2b-check.sh typescript`
from the repository root runs the type check and tests again on the newest `e2b` within the peer range, in a temporary copy
that leaves the lockfile alone (needs network access). Release: `pnpm --filter @anona-labs/compute-sdk version:tag`
then `pnpm --filter @anona-labs/compute-sdk pack`. Releases are published from https://github.com/anonalabs/anona-compute-sdk by its `sdk-publish` workflow.

This is the library only. The `anona-compute` command-line tool is a separate npm package: `@anona-labs/anona-compute`.
