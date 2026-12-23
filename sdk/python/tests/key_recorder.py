"""A local listener that records whether anything reached it and whether the key matched.

It stands in for another provider's API host. Used as an ``http://127.0.0.1``
API URL it reads each request and records whether ``X-API-Key`` equals the key
under test (compared, never stored or printed). Used as ``HTTPS_PROXY`` it
records the ``CONNECT`` target of each https request, which is how a request to
``https://api.<domain>`` is seen without resolving or reaching that domain.
Every TCP connection counts as an arrival.
"""

from __future__ import annotations

import socket
import threading
from typing import List, Optional


class KeyRecorder:
    def __init__(self, key: str) -> None:
        self._key = key
        self.arrivals = 0
        self.key_matched: List[bool] = []
        self.connects: List[str] = []
        self._sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        self._sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        self._sock.bind(("127.0.0.1", 0))
        self._sock.listen(16)
        self.port = self._sock.getsockname()[1]
        self.url = f"http://127.0.0.1:{self.port}"
        self._stop = False
        self._thread = threading.Thread(target=self._serve, daemon=True)

    def _serve(self) -> None:
        while not self._stop:
            try:
                conn, _ = self._sock.accept()
            except OSError:
                return
            with conn:
                self.arrivals += 1
                conn.settimeout(2)
                data = b""
                try:
                    while b"\r\n\r\n" not in data and len(data) < 65536:
                        chunk = conn.recv(4096)
                        if not chunk:
                            break
                        data += chunk
                except OSError:
                    pass
                key: Optional[str] = None
                for line in data.split(b"\r\n")[1:]:
                    name, _, value = line.partition(b":")
                    if name.strip().lower() == b"x-api-key":
                        key = value.strip().decode(errors="replace")
                if data.startswith(b"CONNECT "):
                    self.connects.append(data.split(b" ")[1].decode(errors="replace"))
                    try:
                        conn.sendall(b"HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
                    except OSError:
                        pass
                elif data[:1].isalpha():
                    self.key_matched.append(key == self._key)
                    body = b'{"code":404,"message":"not here"}'
                    try:
                        conn.sendall(
                            b"HTTP/1.1 404 Not Found\r\nContent-Type: application/json\r\n"
                            b"Content-Length: " + str(len(body)).encode() + b"\r\nConnection: close\r\n\r\n" + body
                        )
                    except OSError:
                        pass

    def __enter__(self) -> "KeyRecorder":
        self._thread.start()
        return self

    def __exit__(self, *exc: object) -> None:
        self._stop = True
        self._sock.close()
