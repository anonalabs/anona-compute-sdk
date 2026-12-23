// A local listener that records whether anything reached it and whether the key matched.
//
// It stands in for another provider's API host. Used as an `http://127.0.0.1`
// API URL it reads each request and records whether `X-API-Key` equals the key
// under test (compared, never stored or printed). Used as the `proxy` option it
// records the `CONNECT` target of each https request, which is how a request to
// `https://api.<domain>` is seen without resolving or reaching that domain.
// Every TCP connection counts as an arrival.
import { type Server, type Socket, createServer } from "node:net";
import type { AddressInfo } from "node:net";

export class KeyRecorder {
  arrivals = 0;
  keyMatched: boolean[] = [];
  connects: string[] = [];
  url = "";
  port = 0;
  private server: Server;
  private sockets = new Set<Socket>();

  constructor(private readonly key: string) {
    this.server = createServer((sock) => {
      this.arrivals++;
      this.sockets.add(sock);
      sock.on("close", () => this.sockets.delete(sock));
      sock.on("error", () => {});
      let data = Buffer.alloc(0);
      let done = false;
      sock.on("data", (chunk: Buffer) => {
        if (done) return;
        data = Buffer.concat([data, chunk]);
        const text = data.toString("latin1");
        if (!text.includes("\r\n\r\n") && data.length < 65536) return;
        done = true;
        if (text.startsWith("CONNECT ")) {
          this.connects.push(text.split(" ")[1] ?? "");
          sock.end("HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n");
          return;
        }
        let got: string | undefined;
        for (const line of text.split("\r\n").slice(1)) {
          const i = line.indexOf(":");
          if (i > 0 && line.slice(0, i).trim().toLowerCase() === "x-api-key") got = line.slice(i + 1).trim();
        }
        this.keyMatched.push(got === this.key);
        const body = '{"code":404,"message":"not here"}';
        sock.end(
          `HTTP/1.1 404 Not Found\r\nContent-Type: application/json\r\nContent-Length: ${body.length}\r\nConnection: close\r\n\r\n${body}`,
        );
      });
    });
  }

  async start(): Promise<this> {
    await new Promise<void>((resolve) => this.server.listen(0, "127.0.0.1", resolve));
    this.port = (this.server.address() as AddressInfo).port;
    this.url = `http://127.0.0.1:${this.port}`;
    return this;
  }

  async stop(): Promise<void> {
    for (const s of this.sockets) s.destroy();
    await new Promise<void>((resolve) => this.server.close(() => resolve()));
  }
}
