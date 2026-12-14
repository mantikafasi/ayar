// Runs a real ayar server for the tests: AYAR_BIN names the binary; without it
// the server is built from the repository with `go build`.
import { spawn, execFileSync } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join, dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const repo = resolve(dirname(fileURLToPath(import.meta.url)), "../../..");

function freePort() {
  return new Promise((res, rej) => {
    const s = createServer();
    s.once("error", rej);
    s.listen(0, "127.0.0.1", () => {
      const { port } = s.address();
      s.close(() => res(port));
    });
  });
}

export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

export async function eventually(what, fn, timeoutMs = 10000) {
  const end = Date.now() + timeoutMs;
  let last;
  while (Date.now() < end) {
    try {
      last = await fn();
      if (last) return last;
    } catch (e) {
      last = e;
    }
    await sleep(50);
  }
  throw new Error(`timed out waiting for ${what} (last: ${last instanceof Error ? last.message : JSON.stringify(last)})`);
}

export class TestServer {
  async start() {
    this.dir = mkdtempSync(join(tmpdir(), "ayar-ts-test-"));
    this.bin = process.env.AYAR_BIN;
    if (!this.bin) {
      this.bin = join(this.dir, "ayar");
      execFileSync("go", ["build", "-o", this.bin, "./cmd/ayar"], { cwd: repo, stdio: "inherit" });
    }
    this.port = await freePort();
    this.base = `http://127.0.0.1:${this.port}`;
    this.env = { ...process.env, AYAR_DATA_DIR: join(this.dir, "data"), AYAR_LISTEN: `127.0.0.1:${this.port}` };
    execFileSync(this.bin, ["admin", "create", "manti"], { env: this.env, input: "correct horse\n", stdio: ["pipe", "ignore", "pipe"] });
    await this.run();
    await this.login();
    return this;
  }

  async run() {
    this.proc = spawn(this.bin, ["serve"], { env: this.env, stdio: ["ignore", "ignore", process.env.AYAR_SERVER_LOG ? "inherit" : "ignore"] });
    this.exited = new Promise((r) => this.proc.once("exit", r));
    await eventually("server up", async () => (await fetch(this.base + "/healthz")).ok);
  }

  async stopProcess() {
    if (!this.proc) return;
    this.proc.kill("SIGTERM");
    const t = setTimeout(() => this.proc.kill("SIGKILL"), 5000);
    await this.exited;
    clearTimeout(t);
    this.proc = null;
  }

  async restart(between) {
    await this.stopProcess();
    if (between) await between();
    await this.run();
  }

  async close() {
    await this.stopProcess();
    rmSync(this.dir, { recursive: true, force: true });
  }

  async login() {
    const r = await fetch(this.base + "/ui/api/login", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ username: "manti", password: "correct horse" }),
    });
    if (r.status !== 200) throw new Error("login: " + r.status);
    this.cookie = r.headers.getSetCookie().map((c) => c.split(";")[0]).join("; ");
    this.csrf = (await r.json()).csrf;
  }

  /** A dashboard API call; returns {status, body}. */
  async call(method, path, body) {
    const r = await fetch(this.base + path, {
      method,
      headers: { "Content-Type": "application/json", Cookie: this.cookie, "X-CSRF-Token": this.csrf },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const text = await r.text();
    let json;
    try {
      json = text ? JSON.parse(text) : undefined;
    } catch {
      json = text;
    }
    return { status: r.status, body: json };
  }

  async createApp(slug) {
    const r = await this.call("POST", "/ui/api/apps", { slug, name: slug });
    if (r.status !== 201) throw new Error(`create app: ${r.status} ${JSON.stringify(r.body)}`);
    return r.body.key;
  }
}
