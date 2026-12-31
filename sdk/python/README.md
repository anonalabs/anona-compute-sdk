# anona-compute (Python)

Optional extras for [Anona Compute](https://compute.anonalabs.com) on top of the stock E2B SDK.
The stock SDK already works on its own:

```sh
export E2B_DOMAIN=compute.anonalabs.com
export E2B_API_KEY=ac_...          # an API key from https://compute.anonalabs.com
```

This package adds sandbox sizes, live view tokens, SSH certificates, preview links, public ports and rename.

```sh
pip install anona-compute
```

```python
import anona_compute

anona_compute.configure(api_key="ac_...")       # or set ANONA_API_KEY / E2B_API_KEY
sbx = anona_compute.Sandbox.create("python", size="large")  # a subclass of e2b.Sandbox

url = sbx.live.url(mode="dom")          # view-only embed URL, 600 s
tok = sbx.live.token(scope="control", channels=["pty"], ttl=120)
sbx.live.revoke_all()

cert = sbx.ssh.certificate("~/.ssh/anona_ed25519.pub")
cert.write("~/.ssh/anona_ed25519-cert.pub")
print(sbx.ssh.config(identity_file="~/.ssh/anona_ed25519"))
```

Share a port and name the sandbox:

```python
link = sbx.create_preview_link(3000, ttl=900)   # anyone with link.url can open port 3000 for 15 min
print(link.url, link.expires_at)
sbx.revoke_preview_links()                      # ends every link and live-view token

sbx.make_port_public(8080)                      # paid plans; Free answers 403 public_ports_paid_only
print(sbx.get_access().public_ports)            # (8080,)
sbx.make_port_private(8080)

sbx.rename("nightly-eval")                      # "" removes the name

# The same by sandbox ID, without connecting first:
sandbox_id = sbx.sandbox_id
anona_compute.Sandbox.create_sandbox_preview_link(sandbox_id, 3000)
anona_compute.Sandbox.rename_sandbox(sandbox_id, "nightly-eval")
```

`make_port_private` only takes the port off the public list: a sandbox created with public traffic
allowed (the paid-plan default) stays open on every port, which `get_access().allow_public_traffic` shows.
The other class forms are `revoke_sandbox_preview_links`, `get_sandbox_access`,
`make_sandbox_port_public` and `make_sandbox_port_private`.

Environment mapping: `ANONA_API_KEY` → `E2B_API_KEY`, `ANONA_DOMAIN` → `E2B_DOMAIN`
(default `compute.anonalabs.com`), `ANONA_API_URL` → `E2B_API_URL`, and the same for the
`anona-compute` CLI's names (`ANONA_COMPUTE_API_KEY`, `ANONA_COMPUTE_DOMAIN`, `ANONA_COMPUTE_API_URL`).
Since 0.6.0 each setting is read in the same order as the CLI: an argument, then `ANONA_COMPUTE_*`,
then `ANONA_*`, then `E2B_*`. (Up to 0.5.x, `E2B_*` came first.) `ANONA_API_KEY` counts only when it holds
an `ac_` or `e2b_` key, so an Anona Memory key there is skipped.
When two variables for one setting hold different values, the SDK emits an `AnonaConfigWarning` once,
naming the variable it uses. Set only one of them. To keep the old order, unset the `ANONA_*` names
or pass the key and domain in code.
A `domain=` argument also decides the API URL (`https://api.<domain>`), ahead of any API URL variable;
an explicit API URL argument still wins over it.
An Anona key (`ANONA_API_KEY` or `ANONA_COMPUTE_API_KEY`) is never sent to a host that only
`E2B_DOMAIN`, `E2B_API_URL`, `E2B_SANDBOX_URL` or `E2B_DEBUG` chose, unless that host is `compute.anonalabs.com`:
the request raises `AnonaCredentialError` before anything is sent. The message names what to change: put the
other provider's key in `E2B_API_KEY` and unset the Anona key variables, or set the `ANONA_COMPUTE_*` variable that
outranks the one that chose the host (`ANONA_COMPUTE_API_URL` against `E2B_API_URL`, `ANONA_COMPUTE_DOMAIN` against
`E2B_DOMAIN`), or pass a `domain=` argument.
The reverse is refused too: a key from `E2B_API_KEY` is not sent to a host an `ANONA_*` variable chose while your own
`E2B_DOMAIN`, `E2B_API_URL` or `E2B_SANDBOX_URL` points at a different host that is not `compute.anonalabs.com`,
because that key belongs to that host. `E2B_API_KEY` with an `ANONA_*` host and no such variable is fine.
An empty or whitespace-only variable counts as unset.
`configure()` checks both, then copies the key into `E2B_API_KEY` for the stock E2B SDK. It refuses, before changing
anything, when an Anona key and a different `E2B_API_KEY` are both set: the copy would replace your `E2B_API_KEY` for
the whole process and every child process. Keep one of them, or pass `api_key=` to `configure()`. The same key in both is fine.
That copy is not guarded: an `E2B_*` host variable set after the call is read by the stock SDK alone.

`size` is `small` (1 vCPU, 2 GiB, 10 GiB disk), `medium` (2, 4 GiB, 20 GiB), `large` (4, 8 GiB, 40 GiB) or `xl` (8, 16 GiB, 80 GiB). Without it a sandbox runs at the smallest size its template allows.

When every host is full the API answers `503` with `Should-Retry: true` while it starts another.
`Sandbox.create`, `Sandbox.connect` and `fork` then wait and retry after each `Retry-After` (held between
1 and 30 s) for up to 10 minutes: `wait_for_capacity=` (seconds) and `on_capacity_wait=` per call
or in `configure()`, or `ANONA_COMPUTE_CAPACITY_WAIT`; `0` turns it off. Each wait is logged at
`INFO` on the `anona_compute` logger. Other errors, plan limits included, are raised at once. A fork waits 2 minutes by default instead: a copy can only start on the
server its source runs on, so only another sandbox there ending makes room. When the wait runs out
the last `503` is raised; nothing was forked, and the source is untouched and still running.
`create` and `fork` send an `Idempotency-Key` for you (your own is kept), so a
retry cannot make a second sandbox, and they also retry any other answer marked `Should-Retry: true`.

Timeouts: `pause`, `connect` (which resumes), `create` and `fork` get a request timeout of 6 minutes unless
you set `request_timeout` (other calls keep 60 s). If the connection of a `pause` or `connect` is cut, the
SDK reads the sandbox's state for up to 30 s and succeeds if the sandbox is paused or running. A pause is never
sent again; a connect that did take effect is sent once more, for the `traffic_access_token` that ports of a
private sandbox need. If that fails too, the sandbox is returned without the token; connect again for it.

Errors: a plan limit and a rate limit both can be `429`, but only one is fixed by waiting.

```python
import time

from anona_compute import PlanLimitError, RateLimitedError, Sandbox

try:
    sbx = Sandbox.create("python")
except PlanLimitError as e:     # waiting won't help: stop something or upgrade
    print(e.limit_name, e.current, "of", e.limit, "on", e.plan, e.request_id)
except RateLimitedError as e:   # too many requests: retry after e.retry_after seconds
    time.sleep(e.retry_after or 1)
```

Both carry `error_code`, `limit_name`, `limit`, `current`, `plan`, `status`, `request_id` and
`retry_after` (`None` for a plan limit). A plan limit is `429` for `concurrent_sandboxes`,
`concurrent_vcpu` and `concurrent_at_max_size`, and `403` for every other limit. Each error still
subclasses the E2B exception raised before (`RateLimitException` for a `429`, `SandboxException`
or `AuthenticationException` for a `403`), so existing handlers keep working.

Install the desktop extra with `pip install "anona-compute[desktop]"`.

This is the Python library only. The `anona-compute` command-line tool is a separate npm package: `npm install -g @anona-labs/anona-compute`.

## Development

```sh
uv venv -p 3.12 .venv && uv pip install -p .venv/bin/python -e ".[test]"
.venv/bin/python -m pytest -q          # fake gateway, no network
GATEWAY_URL=... GATEWAY_API_KEY=... .venv/bin/python -m pytest -m gateway
```

The usual run pins the oldest supported `e2b` (2.61.0). To run the same tests against the newest
`e2b` and `e2b-desktop` that `pyproject.toml` allows, resolved from PyPI at run time, run
`sdk/latest-e2b-check.sh python` from the repository root (needs uv and network access).

The version comes from the git tag `sdk-v<version>` (hatch-vcs). A build N commits after the tag
`sdk-v0.5.1` gets the development version `0.5.2.devN+g<sha>`, and a history with no `sdk-v` tag at
all gets `0.1.devN+g<sha>`. `0.0.0` means there was no version information: a build from a tree
with no git metadata, or `anona_compute.__version__` when the package is imported from a source
checkout without being installed. `pip install -e .` gives the checkout its real version.
