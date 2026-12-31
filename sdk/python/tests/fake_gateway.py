"""Test-only fake of the gateway endpoints the SDK extras call.

It is an in-process HTTP server (like Go's httptest.Server). It speaks the wire
contract from plan 05 sections 3.4 and 3.7 and records every request. It is
never used outside tests.
"""

from __future__ import annotations

import base64
import json
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any, Dict, List, Optional, Tuple

API_KEY = "e2b_" + "0123456789abcdef" * 2 + "01234567"


def _b64(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()


def fake_jws(claims: Dict[str, Any]) -> str:
    header = {"alg": "EdDSA", "kid": "test", "typ": "anona-view+jwt"}
    return ".".join(
        [_b64(json.dumps(header).encode()), _b64(json.dumps(claims).encode()), _b64(b"sig")]
    )


class FakeGateway:
    def __init__(self) -> None:
        self.requests: List[Tuple[str, str, Dict[str, str], Optional[Any]]] = []
        self.network_updates: List[Tuple[str, Optional[Any]]] = []
        self.revoked: List[str] = []
        self.sandboxes: Dict[str, Dict[str, Any]] = {}
        # Named snapshots, by id: {"name": str | None, "source": sandbox id}.
        self.snapshots: Dict[str, Dict[str, Any]] = {}
        # Canned errors: (path, status, body, headers), answered in order to
        # POSTs to that path before the normal handling resumes.
        self.faults: List[Tuple[str, int, Dict[str, Any], Dict[str, str]]] = []
        # The next POST to each of these paths is handled (or not, when the value is False) and
        # then the connection is closed without an answer.
        self.cuts: Dict[str, bool] = {}
        # Idempotency-Key of each keyed create, with the sandbox it made.
        self.keys: Dict[str, str] = {}
        # 409, 503, 504 or "drop": lose the answers of the next creates, after recording the sandbox.
        self.lose: List[Any] = []
        # The team's plan; "free" refuses public ports.
        self.plan = "pro"
        gw = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *args: Any) -> None:  # keep test output clean
                pass

            def _send(self, code: int, body: Any = None, headers: Optional[Dict[str, str]] = None) -> None:
                data = b"" if body is None else json.dumps(body).encode()
                self.send_response(code)
                if body is not None:
                    self.send_header("Content-Type", "application/json")
                for k, v in (headers or {}).items():
                    self.send_header(k, v)
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def do_POST(self) -> None:  # noqa: N802
                length = int(self.headers.get("Content-Length") or 0)
                raw = self.rfile.read(length) if length else b""
                body = json.loads(raw) if raw else None
                gw.requests.append(
                    ("POST", self.path, {k.lower(): v for k, v in self.headers.items()}, body)
                )
                if self.headers.get("X-API-Key") != API_KEY:
                    return self._send(401, {"code": 401, "message": "Invalid API key"})
                parts = self.path.strip("/").split("/")
                if self.path in gw.cuts:
                    sb = gw.sandboxes.get(parts[-2])
                    if gw.cuts.pop(self.path) and sb is not None:
                        sb["state"] = "paused" if parts[-1] == "pause" else "running"
                    self.close_connection = True
                    return None
                for i, (path, status, fbody, fheaders) in enumerate(gw.faults):
                    if path == self.path:
                        del gw.faults[i]
                        return self._send(status, fbody, fheaders)
                if self.path == "/v2/sandboxes":
                    # gateway handlers/sandboxes/idempotent.go: a key seen before answers with its sandbox.
                    key = self.headers.get("Idempotency-Key")
                    sid = gw.keys.get(key) if key else None
                    if sid is None:
                        sid = f"sbx{len(gw.sandboxes) + 1:04d}"
                        gw.sandboxes[sid] = {"templateID": body.get("templateID", "base")}
                        if key:
                            gw.keys[key] = sid
                    lose = gw.lose.pop(0) if gw.lose else None
                    if lose == "drop":
                        self.send_response(201)
                        self.send_header("Content-Type", "application/json")
                        self.send_header("Content-Length", "1000")
                        self.end_headers()
                        self.wfile.write(b"{")
                        self.close_connection = True
                        return None
                    if lose:
                        headers = {"Should-Retry": "true", "Retry-After": "0"}
                        body = {"code": lose, "message": f"lost {lose}"}
                        if lose == 409:
                            body["error_code"] = "idempotency_in_progress"
                        return self._send(lose, body, headers)
                    return self._send(201, gw.sandbox_json(sid))
                if parts[0] == "sandboxes" and len(parts) == 3 and parts[2] == "pause":
                    if parts[1] not in gw.sandboxes:
                        return self._send(404, {"code": 404, "message": "sandbox not found"})
                    gw.sandboxes[parts[1]]["state"] = "paused"
                    return self._send(204, None)
                if parts[0] == "sandboxes" and len(parts) == 3 and parts[2] == "timeout":
                    return self._send(204 if parts[1] in gw.sandboxes else 404, None)
                if parts[0] == "sandboxes" and len(parts) == 3 and parts[2] == "fork":
                    if parts[1] not in gw.sandboxes:
                        return self._send(404, {"code": 404, "message": "sandbox not found"})
                    return self._send(201, [{"sandbox": gw.sandbox_json(parts[1])}])
                if parts[0] == "sandboxes" and len(parts) == 3 and parts[2] == "snapshots":
                    if parts[1] not in gw.sandboxes:
                        return self._send(404, {"code": 404, "message": "sandbox not found"})
                    if (body or {}).get("memory") is False:
                        return self._send(400, {"code": 400, "message": "memory=false is not supported"})
                    snap = f"snap_{len(gw.snapshots) + 1:024x}"
                    name = (body or {}).get("name")
                    gw.snapshots[snap] = {"name": name, "source": parts[1]}
                    return self._send(201, gw.snapshot_json(snap))
                if parts[0] == "sandboxes" and len(parts) == 3 and parts[2] == "rollback":
                    if parts[1] not in gw.sandboxes:
                        return self._send(404, {"code": 404, "message": "sandbox not found"})
                    ref = (body or {}).get("snapshotID")
                    if not ref:
                        return self._send(400, {"code": 400, "message": "snapshotID is required"})
                    snap = next(
                        (k for k, v in gw.snapshots.items() if ref in (k, v["name"])), None
                    )
                    if snap is None:
                        return self._send(404, {"code": 404, "message": f"snapshot {ref!r} not found"})
                    if gw.snapshots[snap]["source"] != parts[1]:
                        return self._send(400, {"code": 400, "message": "a sandbox can be rolled back only to its own snapshots"})
                    return self._send(200, {"sandboxID": parts[1], "snapshotID": snap, "status": "success"})
                if parts[:2] == ["v2", "sandboxes"] and parts[-1] == "connect":
                    sid = parts[2]
                    if sid not in gw.sandboxes:
                        return self._send(404, {"code": 404, "message": "sandbox not found"})
                    return self._send(201, gw.sandbox_json(sid))
                if parts[:2] == ["v1", "sandboxes"] and len(parts) == 4:
                    sid, action = parts[2], parts[3]
                    if sid not in gw.sandboxes:
                        return self._send(404, {"code": 404, "message": "sandbox not found"})
                    if action == "viewer-tokens":
                        now = int(time.time())
                        ttl = int(body["ttlSeconds"])
                        claims = {
                            "iss": "https://api.compute.anonalabs.com",
                            "aud": "stream.compute.anonalabs.com",
                            "sub": "key_test",
                            "tid": "org_test",
                            "sbx": sid,
                            "ch": body["channels"],
                            "scp": body["scope"],
                            "ep": 1,
                            "iat": now,
                            "nbf": now,
                            "exp": now + ttl,
                            "jti": "vt_test",
                        }
                        token = fake_jws(claims)
                        mode = body["channels"][0]
                        # The real gateway answers 200 (stream/token/handlers.go).
                        return self._send(
                            200,
                            {
                                "token": token,
                                "expiresAt": time.strftime(
                                    "%Y-%m-%dT%H:%M:%SZ", time.gmtime(now + ttl)
                                ),
                                "embedUrl": f"https://stream.compute.anonalabs.com/embed/v1/{sid}?mode={mode}#t={token}",
                            },
                        )
                    if action == "preview-links":
                        port, ttl = int(body["port"]), int(body.get("ttlSeconds") or 3600)
                        if port in (49983, 49800):
                            return self._send(400, {"code": 400, "message": f"port {port} belongs to the platform"})
                        exp = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(int(time.time()) + ttl))
                        return self._send(
                            201,
                            {
                                "url": f"https://{port}-{sid}.sbx.compute.anonalabs.com/?anona_sig=sig&anona_exp=1",
                                "sandboxID": sid,
                                "port": port,
                                "expiresAt": exp,
                            },
                        )
                    if action == "preview-links:revoke-all":
                        gw.revoked.append(sid)
                        self.send_response(204)
                        self.send_header("Content-Length", "0")
                        self.end_headers()
                        return None
                    if action == "viewer-tokens:revoke-all":
                        gw.revoked.append(sid)
                        return self._send(200, {"epoch": len(gw.revoked)})
                    if action == "ssh-certs":
                        key = body["publicKey"]
                        # 200, and the proxy command names the sandbox (sshca/handler.go).
                        return self._send(
                            200,
                            {
                                "certificate": "ssh-ed25519-cert-v01@openssh.com AAAAfake "
                                + key.split()[1][:8],
                                "user": "user",
                                "host": sid,
                                "proxyCommand": f"anona-compute ssh --proxy {sid}",
                                "expiresAt": time.strftime(
                                    "%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() + 600)
                                ),
                            },
                        )
                return self._send(404, {"code": 404, "message": "not found"})

            def do_GET(self) -> None:  # noqa: N802
                gw.requests.append(("GET", self.path, {k.lower(): v for k, v in self.headers.items()}, None))
                if self.headers.get("X-API-Key") != API_KEY:
                    return self._send(401, {"code": 401, "message": "Invalid API key"})
                parts = self.path.strip("/").split("/")
                if parts[:2] == ["v1", "sandboxes"] and len(parts) == 4 and parts[3] == "access":
                    if parts[2] not in gw.sandboxes:
                        return self._send(404, {"code": 404, "message": "sandbox not found"})
                    return self._send(200, gw.access_json(parts[2]))
                if self.path.split("?")[0] == "/snapshots":
                    return self._send(200, [gw.snapshot_json(s) for s in gw.snapshots])
                # GET /sandboxes/{id} and GET /v2/sandboxes, answered as the
                # gateway does, Anona extensions included (securityNotice).
                if parts[0] == "sandboxes" and len(parts) == 2:
                    if parts[1] not in gw.sandboxes:
                        return self._send(404, {"code": 404, "message": "sandbox not found"})
                    return self._send(200, gw.detail_json(parts[1]))
                if self.path.split("?")[0] == "/v2/sandboxes":
                    return self._send(200, [gw.listed_json(s) for s in gw.sandboxes])
                return self._send(404, {"code": 404, "message": "not found"})

            def do_PUT(self) -> None:  # noqa: N802
                length = int(self.headers.get("Content-Length") or 0)
                raw = self.rfile.read(length) if length else b""
                body = json.loads(raw) if raw else None
                gw.requests.append(("PUT", self.path, {k.lower(): v for k, v in self.headers.items()}, body))
                if self.headers.get("X-API-Key") != API_KEY:
                    return self._send(401, {"code": 401, "message": "Invalid API key"})
                parts = self.path.strip("/").split("/")
                if parts[0] == "sandboxes" and len(parts) == 3 and parts[2] == "network":
                    # E2B's network update, with the gateway's rule for public access:
                    # it can be turned off on a running sandbox, never on.
                    if parts[1] not in gw.sandboxes:
                        return self._send(404, {"code": 404, "message": "sandbox not found"})
                    sb = gw.sandboxes[parts[1]]
                    public = (body or {}).get("allowPublicTraffic")
                    if public is True and not sb.get("allowPublicTraffic"):
                        return self._send(400, {"code": 400, "error_code": "network_setting_fixed",
                                                "message": "public access can be turned off on a running sandbox but not on"})
                    if public is False:
                        sb["allowPublicTraffic"] = False
                    gw.network_updates.append((parts[1], body))
                    return self._send(204, None)
                if parts[:2] != ["v1", "sandboxes"] or len(parts) < 4:
                    return self._send(404, {"code": 404, "message": "not found"})
                sid = parts[2]
                if sid not in gw.sandboxes:
                    return self._send(404, {"code": 404, "message": f"sandbox {sid!r} not found"})
                sb = gw.sandboxes[sid]
                if len(parts) == 5 and parts[3] == "ports":
                    port = int(parts[4])
                    if not isinstance((body or {}).get("public"), bool):
                        return self._send(400, {"code": 400, "message": 'body must be {"public": true|false}'})
                    ports = set(sb.get("publicPorts", []))
                    if body["public"]:
                        if gw.plan == "free":
                            return self._send(403, {"code": 403, "error_code": "public_ports_paid_only", "plan": "free",
                                                    "message": "on the Free plan every port of a sandbox stays private"},
                                              {"Should-Retry": "false"})
                        ports.add(port)
                    else:
                        ports.discard(port)
                    sb["publicPorts"] = sorted(ports)
                    return self._send(200, gw.access_json(sid))
                if len(parts) == 4 and parts[3] == "name":
                    name = (body or {}).get("name")
                    if not isinstance(name, str):
                        return self._send(400, {"code": 400, "message": 'body must be {"name": "..."}'})
                    name = name.strip()
                    if len(name) > 64 or (name and not name[0].isalnum()):
                        return self._send(400, {"code": 400, "message": "name must be 1 to 64 letters, digits, spaces, dots, dashes or underscores, starting with a letter or digit"})
                    sb["name"] = name
                    return self._send(200, {"sandboxID": sid, "name": name})
                return self._send(404, {"code": 404, "message": "not found"})

            def do_DELETE(self) -> None:  # noqa: N802
                gw.requests.append(("DELETE", self.path, {k.lower(): v for k, v in self.headers.items()}, None))
                if self.headers.get("X-API-Key") != API_KEY:
                    return self._send(401, {"code": 401, "message": "Invalid API key"})
                parts = self.path.strip("/").split("/")
                if parts[0] == "templates" and len(parts) == 2 and parts[1] in gw.snapshots:
                    del gw.snapshots[parts[1]]
                    self.send_response(204)
                    self.send_header("Content-Length", "0")
                    self.end_headers()
                    return None
                return self._send(404, {"code": 404, "message": "template or snapshot not found"})

        self._server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self._server.server_address[1]}"
        self._thread = threading.Thread(target=self._server.serve_forever, daemon=True)

    def fail(
        self,
        path: str,
        status: int,
        body: Dict[str, Any],
        headers: Optional[Dict[str, str]] = None,
        times: int = 1,
    ) -> None:
        """Answer the next ``times`` POSTs to ``path`` with this error."""
        self.faults.extend([(path, status, body, dict(headers or {}))] * times)

    def posts(self, path: str) -> int:
        return sum(1 for m, p, _, _ in self.requests if m == "POST" and p == path)

    def sandbox_json(self, sid: str) -> Dict[str, Any]:
        traffic = self.sandboxes[sid].get("trafficToken")
        return {
            **({"trafficAccessToken": traffic} if traffic else {}),
            "sandboxID": sid,
            "templateID": self.sandboxes[sid]["templateID"],
            "clientID": "client",
            "envdVersion": "0.2.0",
            "envdAccessToken": "envd-token",
            "domain": "sbx.compute.anonalabs.com",
        }

    def listed_json(self, sid: str) -> Dict[str, Any]:
        sb = self.sandboxes[sid]
        out = {
            "sandboxID": sid,
            "templateID": sb["templateID"],
            "clientID": "client",
            "startedAt": "2026-12-28T10:00:00Z",
            "endAt": "2026-12-28T10:05:00Z",
            "cpuCount": 2,
            "memoryMB": 2048,
            "diskSizeMB": 1024,
            "state": sb.get("state", "running"),
            "envdVersion": "0.2.0",
            "pausedRetentionSeconds": None,
            "expiresAt": None,
        }
        if sb.get("securityNotice"):
            out["securityNotice"] = sb["securityNotice"]
        return out

    def detail_json(self, sid: str) -> Dict[str, Any]:
        out = self.listed_json(sid)
        out.update({"envdAccessToken": "envd-token", "domain": "sbx.compute.anonalabs.com", "allowInternetAccess": None})
        return out

    def access_json(self, sid: str) -> Dict[str, Any]:
        sb = self.sandboxes[sid]
        return {
            "sandboxID": sid,
            "allowPublicTraffic": sb.get("allowPublicTraffic", False),
            "publicPorts": sb.get("publicPorts", []),
            "idlePauseMinutes": sb.get("idlePauseMinutes", 0),
        }

    def snapshot_json(self, snap: str) -> Dict[str, Any]:
        s = self.snapshots[snap]
        return {
            "snapshotID": snap,
            "names": [s["name"]] if s["name"] else [],
            "sourceSandboxID": s["source"],
            "status": "ready",
        }

    def __enter__(self) -> "FakeGateway":
        self._thread.start()
        return self

    def __exit__(self, *exc: Any) -> None:
        self._server.shutdown()
        self._server.server_close()
