/**
 * Test-only fake of the gateway endpoints the SDK extras call: an in-process
 * HTTP server (like Go's httptest.Server) that speaks the wire contract from
 * plan 05 sections 3.4 and 3.7 and records every request. Never used outside tests.
 */
import { createServer, type IncomingMessage, type Server, type ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";

export const API_KEY = "e2b_" + "0123456789abcdef".repeat(2) + "01234567";

export interface Recorded {
  method: string;
  path: string;
  headers: Record<string, string>;
  body: unknown;
}

const b64 = (s: string) => Buffer.from(s).toString("base64url");

export function fakeJws(claims: object): string {
  return [b64(JSON.stringify({ alg: "EdDSA", kid: "test", typ: "anona-view+jwt" })), b64(JSON.stringify(claims)), b64("sig")].join(".");
}

/** endAt the gateway reports for a sandbox without a deadline (handlers/sandboxes/longrun.go). */
export const NO_DEADLINE = "9999-12-31T23:59:59Z";

/** The gateway's "no deadline" timeout, in seconds (store.NoTimeout). */
const NO_TIMEOUT = -1;

export interface Fault {
  path: string;
  status: number;
  body: unknown;
  headers: Record<string, string>;
}

export class FakeGateway {
  readonly requests: Recorded[] = [];
  /** Canned errors, answered in order to POSTs to their path before the normal handling. */
  readonly faults: Fault[] = [];
  readonly revoked: string[] = [];
  /** endAt is null for a sandbox without a deadline, as in the gateway's table. */
  readonly sandboxes = new Map<string, { templateID: string; endAt: Date | null; publicPorts?: number[]; name?: string; allowPublicTraffic?: boolean; state?: string; trafficToken?: string }>();
  /** The next POST to each of these paths is handled, or not when `applies` is false, and then the connection is dropped. */
  readonly cuts = new Map<string, { applies: boolean }>();
  /** Bodies of PUT /sandboxes/{id}/network, in order. */
  readonly networkUpdates: { id: string; body: unknown }[] = [];
  /** The team's plan; "free" refuses public ports. */
  plan = "pro";
  url = "";
  private server: Server;

  constructor() {
    this.server = createServer((req, res) => {
      void this.handle(req, res);
    });
  }

  async start(): Promise<this> {
    await new Promise<void>((resolve) => this.server.listen(0, "127.0.0.1", resolve));
    this.url = `http://127.0.0.1:${(this.server.address() as AddressInfo).port}`;
    return this;
  }

  async stop(): Promise<void> {
    this.server.closeAllConnections();
    await new Promise<void>((resolve) => this.server.close(() => resolve()));
  }

  /** Answer the next `times` POSTs to `path` with this error. */
  fail(path: string, status: number, body: unknown, headers: Record<string, string> = {}, times = 1): void {
    for (let i = 0; i < times; i++) this.faults.push({ path, status, body, headers });
  }

  /** How many POSTs reached `path`. */
  posts(path: string): number {
    return this.requests.filter((r) => r.method === "POST" && r.path === path).length;
  }

  sandboxJson(id: string) {
    return {
      sandboxID: id,
      templateID: this.sandboxes.get(id)?.templateID ?? "base",
      clientID: "client",
      envdVersion: "0.2.0",
      envdAccessToken: "envd-token",
      ...(this.sandboxes.get(id)?.trafficToken && { trafficAccessToken: this.sandboxes.get(id)!.trafficToken }),
      domain: "sbx.compute.anonalabs.com",
    };
  }

  /** GET /v1/sandboxes/{id}/access (handlers/access/access.go Settings). */
  accessJson(id: string) {
    const sbx = this.sandboxes.get(id)!;
    return { sandboxID: id, allowPublicTraffic: sbx.allowPublicTraffic ?? false, publicPorts: sbx.publicPorts ?? [], idlePauseMinutes: 0 };
  }

  /** The end_at the gateway records for a timeout set now (longrun.go deadline). */
  private deadline(timeout: number): Date | null {
    return timeout === NO_TIMEOUT ? null : new Date(Date.now() + timeout * 1000);
  }

  /** The gateway's timeout checks: an integer at or above `min`, or -1 for no deadline. */
  private badTimeout(t: unknown, min: number): boolean {
    return typeof t !== "number" || !Number.isInteger(t) || (t < min && t !== NO_TIMEOUT);
  }

  private newSandbox(templateID: string, timeout: number): string {
    const id = `sbx${String(this.sandboxes.size + 1).padStart(4, "0")}`;
    this.sandboxes.set(id, { templateID, endAt: this.deadline(timeout) });
    return id;
  }

  /** Idempotency-Key of each keyed create, with the sandbox it made. */
  keys = new Map<string, string>();
  /** Lose the answers of the next creates, after the sandbox is recorded. */
  lose: (409 | 503 | 504 | "drop")[] = [];

  /** Named snapshots, by id. */
  snapshots = new Map<string, { name: string | null; source: string }>();

  private snapshotJson(id: string) {
    const s = this.snapshots.get(id)!;
    return { snapshotID: id, names: s.name ? [s.name] : [], sourceSandboxID: s.source, status: "ready" };
  }

  private send(res: ServerResponse, code: number, body?: unknown, headers: Record<string, string> = {}) {
    if (body === undefined) {
      res.writeHead(code, headers).end();
      return;
    }
    res.writeHead(code, { "Content-Type": "application/json", ...headers }).end(JSON.stringify(body));
  }

  private async handle(req: IncomingMessage, res: ServerResponse) {
    const chunks: Buffer[] = [];
    for await (const c of req) chunks.push(c as Buffer);
    const raw = Buffer.concat(chunks).toString();
    const body = raw ? (JSON.parse(raw) as Record<string, unknown>) : undefined;
    const path = req.url ?? "/";
    const headers: Record<string, string> = {};
    for (const [k, v] of Object.entries(req.headers)) headers[k] = String(v);
    this.requests.push({ method: req.method ?? "", path, headers, body });

    if (req.method !== "POST" && req.method !== "GET" && req.method !== "DELETE" && req.method !== "PUT") return this.send(res, 405, { code: 405, message: "method not allowed" });
    if (headers["x-api-key"] !== API_KEY) return this.send(res, 401, { code: 401, message: "Invalid API key" });

    const parts = path.replace(/^\/+/, "").split("/");
    if (req.method === "DELETE") {
      // DELETE /templates/{id}: E2B's deleteSnapshot. 204, or 404 for one it does not have.
      const id = decodeURIComponent(parts[1] ?? "");
      if (parts[0] === "templates" && parts.length === 2 && this.snapshots.delete(id)) return this.send(res, 204);
      return this.send(res, 404, { code: 404, message: "template or snapshot not found" });
    }
    if (req.method === "PUT" && parts[0] === "sandboxes" && parts.length === 3 && parts[2] === "network") {
      // E2B's network update, with the gateway's rule for public access: off on a running sandbox, never on.
      const id = decodeURIComponent(parts[1] ?? "");
      const sbx = this.sandboxes.get(id);
      if (!sbx) return this.send(res, 404, { code: 404, message: "sandbox not found" });
      const pub = (body ?? {}).allowPublicTraffic;
      if (pub === true && !sbx.allowPublicTraffic) {
        return this.send(res, 400, { code: 400, error_code: "network_setting_fixed", message: "public access can be turned off on a running sandbox but not on" });
      }
      if (pub === false) sbx.allowPublicTraffic = false;
      this.networkUpdates.push({ id, body });
      return this.send(res, 204);
    }
    if (parts[0] === "v1" && parts[1] === "sandboxes" && (req.method === "PUT" || (req.method === "GET" && parts[3] === "access"))) {
      // handlers/access: access settings, public ports and rename.
      const id = decodeURIComponent(parts[2] ?? "");
      const sbx = this.sandboxes.get(id);
      if (!sbx) return this.send(res, 404, { code: 404, message: `sandbox "${id}" not found` });
      if (req.method === "GET" && parts.length === 4) return this.send(res, 200, this.accessJson(id));
      if (parts[3] === "ports" && parts.length === 5) {
        const port = Number(parts[4]);
        if (typeof body?.public !== "boolean") return this.send(res, 400, { code: 400, message: 'body must be {"public": true|false}' });
        const ports = new Set(sbx.publicPorts ?? []);
        if (body.public) {
          if (this.plan === "free") {
            return this.send(
              res,
              403,
              { code: 403, error_code: "public_ports_paid_only", plan: "free", message: "on the Free plan every port of a sandbox stays private" },
              { "Should-Retry": "false" },
            );
          }
          ports.add(port);
        } else ports.delete(port);
        sbx.publicPorts = [...ports].sort((a, b) => a - b);
        return this.send(res, 200, this.accessJson(id));
      }
      if (parts[3] === "name" && parts.length === 4) {
        if (typeof body?.name !== "string") return this.send(res, 400, { code: 400, message: 'body must be {"name": "..."}' });
        const name = body.name.trim();
        if (name.length > 64 || (name !== "" && !/^[\p{L}\p{N}]/u.test(name))) {
          return this.send(res, 400, {
            code: 400,
            message: "name must be 1 to 64 letters, digits, spaces, dots, dashes or underscores, starting with a letter or digit",
          });
        }
        sbx.name = name;
        return this.send(res, 200, { sandboxID: id, name });
      }
      return this.send(res, 404, { code: 404, message: "not found" });
    }
    if (req.method === "GET" && path.split("?")[0] === "/snapshots") {
      return this.send(res, 200, [...this.snapshots.keys()].map((id) => this.snapshotJson(id)));
    }
    if (req.method === "GET") {
      // GET /sandboxes/{id}: what getInfo reads, endAt included.
      const sbx = parts[0] === "sandboxes" && parts.length === 2 ? this.sandboxes.get(parts[1] ?? "") : undefined;
      if (!sbx) return this.send(res, 404, { code: 404, message: "sandbox not found" });
      const now = new Date().toISOString();
      return this.send(res, 200, {
        ...this.sandboxJson(parts[1] ?? ""),
        startedAt: now,
        endAt: sbx.endAt === null ? NO_DEADLINE : sbx.endAt.toISOString(),
        state: sbx.state ?? "running",
        cpuCount: 2,
        memoryMB: 1024,
        diskSizeMB: 4096,
      });
    }
    const cut = this.cuts.get(path);
    if (cut) {
      this.cuts.delete(path);
      const sbx = this.sandboxes.get(parts[parts.length - 2] ?? "");
      if (sbx && cut.applies) sbx.state = path.endsWith("/pause") ? "paused" : "running";
      req.socket.destroy();
      return;
    }
    const fault = this.faults.findIndex((f) => f.path === path);
    if (fault >= 0) {
      const [f] = this.faults.splice(fault, 1);
      return this.send(res, f!.status, f!.body, f!.headers);
    }
    if (path === "/v2/sandboxes") {
      // create.go: the v2 create takes a timeout of at least 1 s, or -1.
      const timeout = body?.timeout ?? 300;
      if (this.badTimeout(timeout, 1)) return this.send(res, 400, { code: 400, message: "timeout must be >= 1, or -1 for no limit" });
      // idempotent.go: a key seen before answers with its sandbox.
      const key = req.headers["idempotency-key"] as string | undefined;
      const id = (key && this.keys.get(key)) || this.newSandbox(String(body?.templateID ?? "base"), timeout as number);
      if (key) this.keys.set(key, id);
      const lose = this.lose.shift();
      if (lose === "drop") {
        res.writeHead(201, { "Content-Type": "application/json", "Content-Length": "1000" });
        res.write("{", () => req.socket.destroy());
        return;
      }
      if (lose) {
        const headers = { "Should-Retry": "true", "Retry-After": "0" };
        const error_code = lose === 409 ? "idempotency_in_progress" : undefined;
        return this.send(res, lose, { code: lose, error_code, message: `lost ${lose}` }, headers);
      }
      return this.send(res, 201, this.sandboxJson(id));
    }
    if (parts[0] === "v2" && parts[1] === "sandboxes" && parts[3] === "connect") {
      const id = parts[2] ?? "";
      const sbx = this.sandboxes.get(id);
      if (!sbx) return this.send(res, 404, { code: 404, message: "sandbox not found" });
      if (body?.timeout !== undefined) {
        if (this.badTimeout(body.timeout, 1)) return this.send(res, 400, { code: 400, message: "timeout must be >= 1, or -1 for no limit" });
        sbx.endAt = this.deadline(body.timeout as number);
      }
      return this.send(res, 201, this.sandboxJson(id));
    }
    if (parts[0] === "sandboxes" && parts.length === 3 && parts[2] === "pause") {
      const sbx = this.sandboxes.get(parts[1] ?? "");
      if (!sbx) return this.send(res, 404, { code: 404, message: "sandbox not found" });
      sbx.state = "paused";
      return this.send(res, 204);
    }
    if (parts[0] === "sandboxes" && parts.length === 3 && parts[2] === "timeout") {
      // lifecycle.go setTimeout: 0 or more seconds (0 ends it now), or -1. 204.
      const sbx = this.sandboxes.get(parts[1] ?? "");
      if (!sbx) return this.send(res, 404, { code: 404, message: "sandbox not found" });
      if (this.badTimeout(body?.timeout, 0)) {
        return this.send(res, 400, { code: 400, message: "timeout is required and must be >= 0, or -1 for no limit" });
      }
      sbx.endAt = this.deadline(body?.timeout as number);
      return this.send(res, 204);
    }
    if (parts[0] === "sandboxes" && parts.length === 3 && parts[2] === "snapshots") {
      // snapshots.go: a named snapshot of a running sandbox; memory=false is refused.
      if (!this.sandboxes.has(parts[1] ?? "")) return this.send(res, 404, { code: 404, message: "sandbox not found" });
      if (body?.memory === false) return this.send(res, 400, { code: 400, message: "memory=false is not supported" });
      const id = `snap_${(this.snapshots.size + 1).toString(16).padStart(24, "0")}`;
      this.snapshots.set(id, { name: (body?.name as string | undefined) ?? null, source: parts[1] ?? "" });
      return this.send(res, 201, this.snapshotJson(id));
    }
    if (parts[0] === "sandboxes" && parts.length === 3 && parts[2] === "rollback") {
      // rollback.go: only to a snapshot of the same sandbox.
      const sid = parts[1] ?? "";
      if (!this.sandboxes.has(sid)) return this.send(res, 404, { code: 404, message: "sandbox not found" });
      const ref = body?.snapshotID as string | undefined;
      if (!ref) return this.send(res, 400, { code: 400, message: "snapshotID is required" });
      const snap = [...this.snapshots.entries()].find(([id, s]) => id === ref || s.name === ref);
      if (!snap) return this.send(res, 404, { code: 404, message: `snapshot "${ref}" not found` });
      if (snap[1].source !== sid) {
        return this.send(res, 400, { code: 400, message: "a sandbox can be rolled back only to its own snapshots" });
      }
      return this.send(res, 200, { sandboxID: sid, snapshotID: snap[0], status: "success" });
    }
    if (parts[0] === "sandboxes" && parts.length === 3 && parts[2] === "fork") {
      // fork.go: 0 or more seconds, or -1; one result per fork.
      const parent = this.sandboxes.get(parts[1] ?? "");
      if (!parent) return this.send(res, 404, { code: 404, message: "sandbox not found" });
      const timeout = body?.timeout ?? 15;
      if (this.badTimeout(timeout, 0)) return this.send(res, 400, { code: 400, message: "timeout must be >= 0, or -1 for no limit" });
      const count = Number(body?.count ?? 1);
      const out = Array.from({ length: count }, () => ({ sandbox: this.sandboxJson(this.newSandbox(parent.templateID, timeout as number)) }));
      return this.send(res, 201, out);
    }
    if (parts[0] === "v1" && parts[1] === "sandboxes" && parts.length === 4) {
      const id = decodeURIComponent(parts[2] ?? "");
      const action = parts[3];
      if (!this.sandboxes.has(id)) return this.send(res, 404, { code: 404, message: "sandbox not found" });
      if (action === "viewer-tokens") {
        const now = Math.floor(Date.now() / 1000);
        const ttl = Number(body?.ttlSeconds);
        const channels = body?.channels as string[];
        const token = fakeJws({
          iss: "https://api.compute.anonalabs.com",
          aud: "stream.compute.anonalabs.com",
          sub: "key_test",
          tid: "org_test",
          sbx: id,
          ch: channels,
          scp: body?.scope,
          ep: 1,
          iat: now,
          nbf: now,
          exp: now + ttl,
          jti: "vt_test",
        });
        // The real gateway answers 200 (stream/token/handlers.go).
        return this.send(res, 200, {
          token,
          expiresAt: new Date((now + ttl) * 1000).toISOString(),
          embedUrl: `https://stream.compute.anonalabs.com/embed/v1/${id}?mode=${channels[0]}#t=${token}`,
        });
      }
      if (action === "preview-links") {
        // handlers/access mint: 201, platform ports refused.
        const port = Number(body?.port);
        const ttl = Number(body?.ttlSeconds ?? 3600);
        if (port === 49983 || port === 49800) return this.send(res, 400, { code: 400, message: `port ${port} belongs to the platform` });
        return this.send(res, 201, {
          url: `https://${port}-${id}.sbx.compute.anonalabs.com/?anona_sig=sig&anona_exp=1`,
          sandboxID: id,
          port,
          expiresAt: new Date(Date.now() + ttl * 1000).toISOString().replace(/\.\d+Z$/, "Z"),
        });
      }
      if (action === "preview-links:revoke-all") {
        this.revoked.push(id);
        return this.send(res, 204);
      }
      if (action === "viewer-tokens:revoke-all") {
        this.revoked.push(id);
        return this.send(res, 200, { epoch: this.revoked.length });
      }
      if (action === "ssh-certs") {
        const key = String(body?.publicKey ?? "");
        // 200, and the proxy command names the sandbox (sshca/handler.go).
        return this.send(res, 200, {
          certificate: "ssh-ed25519-cert-v01@openssh.com AAAAfake " + (key.split(" ")[1] ?? "").slice(0, 8),
          user: "user",
          host: id,
          proxyCommand: `anona-compute ssh --proxy ${id}`,
          expiresAt: new Date(Date.now() + 600_000).toISOString(),
        });
      }
    }
    return this.send(res, 404, { code: 404, message: "not found" });
  }
}
