#!/usr/bin/env python3
"""Writes settings-precedence.json: the cases both SDKs (and their Runners) are tested
against, with the expected result computed here from the rules below, independently
of either SDK's code.

  python3 sdk/testdata/gen_settings_precedence.py          rewrite the file
  python3 sdk/testdata/gen_settings_precedence.py --check  exit 1 if it is stale

The rules (SDK 0.6.0):
  key      argument, ANONA_COMPUTE_API_KEY, ANONA_API_KEY (only an ac_/e2b_ key; a
           Memory key there is skipped), E2B_API_KEY.
  API URL  argument api_url; argument domain (not in debug mode); ANONA_COMPUTE_API_URL,
           ANONA_API_URL, E2B_API_URL; http://localhost:3000 when E2B_DEBUG=true;
           argument domain; ANONA_COMPUTE_DOMAIN, ANONA_DOMAIN, E2B_DOMAIN as
           https://api.<domain>; https://api.compute.anonalabs.com.
  refusal  a key from an ANONA_* variable is never sent to a host that only an E2B_*
           variable chose: the API URL was decided by E2B_DOMAIN, E2B_API_URL or
           E2B_DEBUG, is not compute.anonalabs.com, and would differ with those
           variables unset; or E2B_SANDBOX_URL is set to a host that is not Anona's
           (and no sandbox_url argument). The error names that variable.
"""
import itertools
import json
import sys
from pathlib import Path

OUT = Path(__file__).with_name("settings-precedence.json")
DEFAULT = "https://api.compute.anonalabs.com"
ANONA = {"https://compute.anonalabs.com", "https://api.compute.anonalabs.com"}
FOREIGN_DOMAIN = "e2b.invalid"
FOREIGN_URL = "https://api.e2b.invalid"
STAGING = "staging.compute.example"

KEYS = {
    "none": ({}, {}),
    "argument": ({}, {"api_key": "ac_argument"}),
    "ANONA_COMPUTE_API_KEY": ({"ANONA_COMPUTE_API_KEY": "ac_compute"}, {}),
    "ANONA_API_KEY": ({"ANONA_API_KEY": "ac_anona"}, {}),
    "ANONA_API_KEY memory": ({"ANONA_API_KEY": "anona_mem_x"}, {}),
    "E2B_API_KEY": ({"E2B_API_KEY": "e2b_e2bkey"}, {}),
    "ANONA_API_KEY + E2B_API_KEY": ({"ANONA_API_KEY": "ac_anona", "E2B_API_KEY": "e2b_e2bkey"}, {}),
    "all three": ({"ANONA_COMPUTE_API_KEY": "ac_compute", "ANONA_API_KEY": "ac_anona", "E2B_API_KEY": "e2b_e2bkey"}, {}),
    "memory + E2B_API_KEY": ({"ANONA_API_KEY": "anona_mem_x", "E2B_API_KEY": "e2b_e2bkey"}, {}),
    "argument + all three": ({"ANONA_COMPUTE_API_KEY": "ac_compute", "ANONA_API_KEY": "ac_anona", "E2B_API_KEY": "e2b_e2bkey"}, {"api_key": "ac_argument"}),
}

HOSTS = {
    "default": ({}, {}),
    "E2B_DOMAIN anona": ({"E2B_DOMAIN": "compute.anonalabs.com"}, {}),
    "E2B_DOMAIN foreign": ({"E2B_DOMAIN": FOREIGN_DOMAIN}, {}),
    "E2B_API_URL foreign": ({"E2B_API_URL": FOREIGN_URL}, {}),
    "E2B_API_URL anona": ({"E2B_API_URL": DEFAULT}, {}),
    "E2B_SANDBOX_URL foreign": ({"E2B_SANDBOX_URL": "https://sbx.e2b.invalid"}, {}),
    "E2B_DEBUG": ({"E2B_DEBUG": "true"}, {}),
    "ANONA_DOMAIN": ({"ANONA_DOMAIN": STAGING}, {}),
    "ANONA_COMPUTE_DOMAIN": ({"ANONA_COMPUTE_DOMAIN": STAGING}, {}),
    "ANONA_API_URL": ({"ANONA_API_URL": f"https://api.{STAGING}"}, {}),
    "ANONA_COMPUTE_API_URL": ({"ANONA_COMPUTE_API_URL": f"https://api.{STAGING}"}, {}),
    "ANONA_DOMAIN + E2B_DOMAIN foreign": ({"ANONA_DOMAIN": STAGING, "E2B_DOMAIN": FOREIGN_DOMAIN}, {}),
    "ANONA_COMPUTE_DOMAIN + ANONA_DOMAIN": ({"ANONA_COMPUTE_DOMAIN": STAGING, "ANONA_DOMAIN": "other.compute.example"}, {}),
    "ANONA_DOMAIN + E2B_API_URL foreign": ({"ANONA_DOMAIN": STAGING, "E2B_API_URL": FOREIGN_URL}, {}),
    "ANONA_DOMAIN + E2B_API_URL same": ({"ANONA_DOMAIN": STAGING, "E2B_API_URL": f"https://api.{STAGING}"}, {}),
    "ANONA_API_URL + E2B_API_URL foreign": ({"ANONA_API_URL": f"https://api.{STAGING}", "E2B_API_URL": FOREIGN_URL}, {}),
    "ANONA_DOMAIN + E2B_DEBUG": ({"ANONA_DOMAIN": STAGING, "E2B_DEBUG": "true"}, {}),
    "argument domain + E2B_API_URL foreign": ({"E2B_API_URL": FOREIGN_URL}, {"domain": STAGING}),
    "argument domain + E2B_DOMAIN foreign": ({"E2B_DOMAIN": FOREIGN_DOMAIN}, {"domain": STAGING}),
    "argument api_url + ANONA_API_URL": ({"ANONA_API_URL": "https://api.other.compute.example"}, {"api_url": f"https://api.{STAGING}"}),
    "argument domain foreign": ({}, {"domain": FOREIGN_DOMAIN}),
}


def key_source(env, args):
    if args.get("api_key"):
        return "argument"
    for name in ("ANONA_COMPUTE_API_KEY", "ANONA_API_KEY", "E2B_API_KEY"):
        v = env.get(name)
        if name == "ANONA_API_KEY" and v and not v.startswith(("ac_", "e2b_")):
            continue
        if v:
            return name
    return None


def api_url(env, args, hidden=()):
    def get(n):
        return None if n in hidden else env.get(n)

    if args.get("api_url"):
        return args["api_url"], "argument"
    debug = (get("E2B_DEBUG") or "false").lower() == "true"
    if args.get("domain") and not debug:
        return f"https://api.{args['domain']}", "argument"
    for n in ("ANONA_COMPUTE_API_URL", "ANONA_API_URL", "E2B_API_URL"):
        if get(n):
            return get(n), n
    if debug:
        return "http://localhost:3000", "E2B_DEBUG"
    if args.get("domain"):
        return f"https://api.{args['domain']}", "argument"
    for n in ("ANONA_COMPUTE_DOMAIN", "ANONA_DOMAIN", "E2B_DOMAIN"):
        if get(n):
            return f"https://api.{get(n)}", n
    return DEFAULT, "default"


def refused(env, args):
    src = key_source(env, args)
    if not src or not src.startswith("ANONA_"):
        return None
    user = [n for n in ("E2B_DOMAIN", "E2B_API_URL", "E2B_SANDBOX_URL", "E2B_DEBUG") if env.get(n)]
    url, by = api_url(env, args)
    if by in user and url not in ANONA and url != api_url(env, args, user)[0]:
        return by
    sb = env.get("E2B_SANDBOX_URL")
    if sb and sb not in ANONA:
        return "E2B_SANDBOX_URL"
    return None


def cases():
    out = []
    for (kname, (kenv, kargs)), (hname, (henv, hargs)) in itertools.product(KEYS.items(), HOSTS.items()):
        env = {**kenv, **henv}
        args = {**kargs, **hargs}
        url, by = api_url(env, args)
        out.append({
            "name": f"key {kname}; host {hname}",
            "env": env,
            "args": args,
            "expect": {
                "api_key_from": key_source(env, args),
                "api_url": url,
                "api_url_from": by,
                "refused": refused(env, args),
            },
        })
    return out


def render():
    return json.dumps({"_generated_by": "sdk/testdata/gen_settings_precedence.py", "cases": cases()}, indent=1, sort_keys=True) + "\n"


if __name__ == "__main__":
    text = render()
    if sys.argv[1:] == ["--check"]:
        if not OUT.exists() or OUT.read_text() != text:
            sys.exit(f"{OUT.name} is stale: run python3 sdk/testdata/gen_settings_precedence.py")
        sys.exit(0)
    OUT.write_text(text)
    print(f"wrote {len(cases())} cases to {OUT}")
