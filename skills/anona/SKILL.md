---
name: anona
description: Working inside an Anona Compute sandbox. Use when you need to know what this machine is, which tools are installed, how to reach the screen through the computer-use MCP server, or how credentials and network access work here.
---

# Anona Compute sandbox

You are running inside an Anona Compute sandbox: a microVM with its own
kernel, created from the `coding-agent` template. It is
disposable; anything worth keeping must be committed and pushed, or written
where the owner asked.

## Machine

- Ubuntu 24.04, user `user` (uid 1000) with passwordless `sudo`, home `/home/user`.
- Installed: git, gh, Node.js 24 (npm, pnpm), Bun, Python 3.12 with uv and a
  virtualenv at `/opt/venv`, Rust (rustup), Java 21, Docker CLI with buildx
  and compose, Google Chrome, ripgrep, build-essential.
- No Docker daemon and no desktop run by default. `docker` commands need a
  daemon the owner provides.
- `npm install -g` installs into `~/.npm-global`; `pip install` goes into
  `/opt/venv`; `cargo install` into `~/.cargo`.

## Screen (computer-use MCP server)

The `anona-computer-use` MCP server is configured for every installed coding
agent. It controls this sandbox's own X desktop, the one the owner sees in the
Desktop live view. Its tools use the action names of Anthropic's computer-use
tool:

- `screenshot`, `zoom` (a region at full detail), `cursor_position`,
  `screen_size`
- `left_click`, `right_click`, `middle_click`, `double_click`, `triple_click`
  (optional `text` holds modifiers, e.g. `shift`)
- `mouse_move`, `left_click_drag`, `left_mouse_down`, `left_mouse_up`
- `scroll` (`scroll_direction` up/down/left/right, `scroll_amount`)
- `type` (any text, typed literally), `key` (xdotool syntax: `Return`,
  `ctrl+s`, `alt+Tab`), `hold_key`, `wait`

Take a screenshot first. Coordinates are `[x, y]` in pixels of the screenshot:
a screen larger than 1280x800 is scaled down for the image and the server
scales your coordinates back, so never convert them yourself.

In `agent-desktop` the first call starts the desktop if nothing has (a few
seconds). In `coding-agent` there is no desktop and the tools return an error
until you start one (Xvfb, xdotool and scrot are installed):

```bash
Xvfb :0 -screen 0 1280x800x24 >/dev/null 2>&1 &
DISPLAY=:0 google-chrome --no-first-run https://example.com &
```

## Credentials and network

- Model-provider keys are not stored in this sandbox's environment. Requests
  to providers bound by the owner are authenticated by the platform's egress
  proxy; do not ask for, print or write API keys.
- Outbound network follows the owner's egress policy and may be restricted.
  A failed connection to a host outside the policy is expected, not a bug to
  work around.
- TLS goes through the platform's egress proxy; its CA is in the system
  bundle (`/etc/ssl/certs/ca-certificates.crt`), and `SSL_CERT_FILE`,
  `REQUESTS_CA_BUNDLE`, `NODE_EXTRA_CA_CERTS` and `GIT_SSL_CAINFO` point at it.

## Asking a person for help

Some steps only a person can do: a login or password, an MFA or one-time
code, a CAPTCHA, a payment or any irreversible step, or anything that needs
someone's approval before you go on. Do not guess, retry in a loop or work
around it. Ask.

This only works when the owner has turned it on. If the `ask_for_help` tool is
not in your tool list, or `ANONA_HELP_TOKEN` is not set, it is off for this
sandbox: stop and say plainly what you are blocked on.

- **MCP tool:** call `ask_for_help` on the `anona-computer-use` server with a
  short `reason` ("login needed") and a `message` saying what you were doing
  and what the person must do. It waits about 45 seconds and returns `done`,
  `still_waiting` or `timed_out`. **On `still_waiting`, call `wait_for_help`
  with the `id` it names straight away, and keep calling it until the answer
  is `done` or `timed_out`.** A person takes minutes: never end your turn,
  give up or carry on while the answer is `still_waiting`. The request
  itself lasts `timeout_seconds` (default 15 minutes).
- **No MCP tool (any shell):** the same call over HTTP. The credentials are
  already in this sandbox; `/run/anona/help.env` has them if your shell does
  not:

  ```bash
  . /run/anona/help.env 2>/dev/null; export ANONA_HELP_TOKEN ANONA_HELP_URL
  H="X-Anona-Help-Token: $ANONA_HELP_TOKEN"   # names this sandbox; not Authorization, which a vault rule may rewrite
  RID=$(curl -fsS -X POST "$ANONA_HELP_URL/v1/sandbox-help/requests" -H "$H" \
    -H 'Content-Type: application/json' \
    -d '{"reason":"login needed","message":"Sign in to the portal"}' | python3 -c 'import sys,json; print(json.load(sys.stdin)["id"])')
  # Repeat until .status is not "open" (each call waits up to 50 s):
  curl -fsS "$ANONA_HELP_URL/v1/sandbox-help/requests/$RID?wait=50" -H "$H" | python3 -c 'import sys,json; print(json.load(sys.stdin)["status"])'
  ```

  The status ends as `done` or `timed_out`.

What to do:

- Never ask the person for a password, code or card number in chat, in the
  reason or in the message. They type it themselves in the live view.
- While you wait, do nothing on the screen: they are using it. Do not click,
  type or navigate.
- On `still_waiting`, the person has not finished: call `wait_for_help` again.
- On `done`, take a screenshot to see where things stand, then continue.
- On `timed_out`, nobody came. Stop, and report that you are blocked and
  exactly what is needed. Do not continue as if it had been done; asking
  again is fine if the person said they were on their way.
