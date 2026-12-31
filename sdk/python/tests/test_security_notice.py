"""The gateway's securityNotice (an Anona extension on GET /sandboxes/{id}
and the sandbox lists) must not break the plain E2B SDK: a sandbox that
carries one still parses, in get_info and in list."""

import e2b

from fake_gateway import API_KEY

NOTICE = {
    "code": "template_outdated_critical",
    "message": "This sandbox was started from an older template version with a known critical "
    "security issue. Create a new one to get the fix.",
}


def test_e2b_parses_a_sandbox_with_a_security_notice(gateway):
    gateway.sandboxes["sbx-old"] = {"templateID": "base", "securityNotice": NOTICE}
    gateway.sandboxes["sbx-new"] = {"templateID": "base", "state": "paused"}

    info = e2b.Sandbox.get_info("sbx-old", api_key=API_KEY, api_url=gateway.url)
    assert info.sandbox_id == "sbx-old"
    assert info.template_id == "base"
    assert info.state.value == "running"
    assert ("GET", "/sandboxes/sbx-old") in [(m, p) for m, p, _, _ in gateway.requests]

    listed = e2b.Sandbox.list(api_key=API_KEY, api_url=gateway.url).next_items()
    assert sorted(s.sandbox_id for s in listed) == ["sbx-new", "sbx-old"]
    assert {s.sandbox_id: s.state.value for s in listed} == {"sbx-old": "running", "sbx-new": "paused"}
    assert any(p.startswith("/v2/sandboxes") for m, p, _, _ in gateway.requests if m == "GET")
