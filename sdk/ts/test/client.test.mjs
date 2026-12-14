// End-to-end tests of the compiled client against a real ayar server.
// Run: npm run build && node --test test/
import { describe, it, before, after } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, statSync } from "node:fs";
import { join } from "node:path";
import { Client, SetError, OfflineError, TimeoutError, wsURL } from "../dist/index.js";
import { TestServer, eventually, sleep } from "./server.mjs";

const SLUG = "music-bot";

const schema = {
  sections: [
    {
      id: "general",
      label: "General",
      fields: [
        { key: "prefix", type: "string", default: "!", max_len: 5 },
        { key: "volume", type: "int", default: 50, min: 0, max: 150, scoped: true },
        { key: "greeting", type: "string", default: "hello", scoped: true },
        { key: "version", type: "string", default: "", readonly: true },
      ],
    },
  ],
};

const actions = [
  { id: "restart", label: "Restart", danger: true },
  { id: "say", scoped: true, fields: [{ key: "text", type: "string", required: true }] },
  { id: "fail" },
  { id: "nohandler" },
];

function quietLogger(lines = []) {
  const rec = (level) => (msg, ...a) => lines.push(`${level} ${msg} ${a.map((x) => JSON.stringify(x)).join(" ")}`);
  return { lines, debug() {}, info: rec("info"), warn: rec("warn"), error: rec("error") };
}

// Wraps the global WebSocket to record the message types the client receives.
function spyFactory(seen) {
  return (url, opts) => {
    const ws = new WebSocket(url, { protocols: opts.protocols, headers: opts.headers });
    const proxy = {
      get readyState() {
        return ws.readyState;
      },
      get protocol() {
        return ws.protocol;
      },
      send: (d) => ws.send(d),
      close: (c, r) => ws.close(c, r),
      onopen: null,
      onmessage: null,
      onclose: null,
      onerror: null,
    };
    ws.onopen = (e) => proxy.onopen?.(e);
    ws.onmessage = (e) => {
      seen.push(JSON.parse(e.data).t);
      proxy.onmessage?.(e);
    };
    ws.onclose = (e) => proxy.onclose?.(e);
    ws.onerror = (e) => proxy.onerror?.(e);
    return proxy;
  };
}

describe("ayar client against a real server", () => {
  /** @type {TestServer} */
  let srv;
  let key;
  let client;
  let cachePath;
  const changes = [];
  const scopeChanges = [];
  const seen = [];

  before(async () => {
    srv = await new TestServer().start();
    key = await srv.createApp(SLUG);
    cachePath = join(srv.dir, "cache.json");
    client = new Client({
      url: srv.base,
      key,
      instance: "ts-a",
      schema,
      scope: { label: "Host", plural: "Hosts" },
      actions,
      dashboard: [{ title: "Players", metric: "players", type: "stat", agg: "last" }],
      cachePath,
      logger: quietLogger(),
      minBackoffMs: 50,
      maxBackoffMs: 400,
      metricsEveryMs: 300,
      webSocket: spyFactory(seen),
    });
    client.onChange((keys) => changes.push(keys));
    client.onScopeChange((scope, keys) => scopeChanges.push([scope, keys.sort()]));
  });

  after(async () => {
    await client?.close();
    await srv?.close();
  });

  it("builds WebSocket URLs like the Go SDK", () => {
    assert.equal(wsURL("https://x.example"), "wss://x.example/v1/ws");
    assert.equal(wsURL("http://127.0.0.1:8080/"), "ws://127.0.0.1:8080/v1/ws");
    assert.equal(wsURL("wss://x.example/ayar/v1/ws"), "wss://x.example/ayar/v1/ws");
    assert.throws(() => wsURL("ftp://x"));
  });

  it("is offline before start", async () => {
    assert.equal(client.state, "connecting");
    await assert.rejects(client.set({ prefix: "x" }), OfflineError);
    assert.equal(client.get("prefix"), "!", "schema default before any sync");
  });

  it("connects, gets a snapshot and registers the schema", async () => {
    client.start();
    await client.ready(10000);
    assert.equal(client.state, "online");
    assert.ok(seen.includes("snapshot"));
    assert.equal(client.get("prefix"), "!");
    assert.equal(client.get("volume") + 1, 51);
    assert.equal(client.get("missing", 7), 7);
    assert.deepEqual(Object.keys(client.values()).sort(), ["greeting", "prefix", "version", "volume"]);
    const app = await srv.call("GET", `/ui/api/apps/${SLUG}`);
    assert.equal(app.status, 200);
    const text = JSON.stringify(app.body);
    assert.ok(text.includes('"Host"'), "scope sent with the schema");
    assert.ok(text.includes('"restart"'), "actions sent with the schema");
    assert.ok(text.includes("ts-a"), "instance listed");
  });

  it("fires onChange for a change made in the dashboard", async () => {
    let got = null;
    const off = client.onChange((keys) => (got = keys));
    const r = await srv.call("PATCH", `/ui/api/apps/${SLUG}/values`, { values: { prefix: "?" } });
    assert.equal(r.status, 200);
    await eventually("onChange", () => got);
    assert.deepEqual(got, ["prefix"]);
    assert.equal(client.get("prefix"), "?");
    assert.equal(client.rev, r.body.rev);
    off();
    got = null;
    await srv.call("PATCH", `/ui/api/apps/${SLUG}/values`, { values: { prefix: "!!" } });
    await eventually("value", () => client.get("prefix") === "!!");
    assert.equal(got, null, "unsubscribed listener not called");
  });

  it("sets its own values and reports rejections", async () => {
    const rev = await client.set({ version: "1.2.3" });
    assert.ok(rev > 0);
    await eventually("set applied", () => client.get("version") === "1.2.3");
    await assert.rejects(client.set({ volume: 500 }), (e) => e instanceof SetError && typeof e.errors.volume === "string");
  });

  it("sets and removes scope overrides with setFor", async () => {
    scopeChanges.length = 0;
    await client.setFor("web-1", { greeting: "hi web" });
    await eventually("scope change", () => scopeChanges.find(([s]) => s === "web-1"));
    assert.deepEqual(scopeChanges.find(([s]) => s === "web-1"), ["web-1", ["greeting"]]);
    assert.equal(client.getFor("web-1", "greeting"), "hi web");
    assert.equal(client.getFor("db-1", "greeting"), "hello");
    assert.equal(client.valuesFor("web-1").greeting, "hi web");
    assert.equal(client.valuesFor("web-1").volume, 50);
    assert.deepEqual(client.overrides("web-1"), { greeting: "hi web" });
    assert.deepEqual(client.overrides(), { "web-1": { greeting: "hi web" } });
    await assert.rejects(client.setFor("web-1", { volume: 999 }), SetError);
    await client.setFor("web-1", { greeting: null });
    await eventually("override removed", () => client.getFor("web-1", "greeting") === "hello");
    assert.deepEqual(client.scopesWithOverrides(), []);
  });

  it("applies overrides made in the dashboard and passes global changes to scopes", async () => {
    scopeChanges.length = 0;
    const r = await srv.call("PATCH", `/ui/api/apps/${SLUG}/scopes/db-1`, { values: { volume: 90 } });
    assert.equal(r.status, 200, JSON.stringify(r.body));
    await eventually("override", () => client.getFor("db-1", "volume") === 90);
    assert.deepEqual(scopeChanges, [["db-1", ["volume"]]]);
    assert.equal(client.get("volume"), 50);

    // A global change reaches db-1 for keys it doesn't override only.
    scopeChanges.length = 0;
    changes.length = 0;
    await srv.call("PATCH", `/ui/api/apps/${SLUG}/values`, { values: { volume: 70, greeting: "hey" } });
    await eventually("global change", () => changes.length > 0);
    assert.deepEqual(changes[0].sort(), ["greeting", "volume"]);
    assert.deepEqual(scopeChanges, [["db-1", ["greeting"]]]);
    assert.equal(client.getFor("db-1", "volume"), 90);
    assert.equal(client.getFor("db-1", "greeting"), "hey");
  });

  it("reports scopes", async () => {
    await client.reportScopes([
      { id: "web-1", name: "Web 1" },
      { id: "db-1", name: "Database" },
    ]);
    const list = await eventually("scopes listed", async () => {
      const r = await srv.call("GET", `/ui/api/apps/${SLUG}/scopes`);
      return r.body?.length >= 2 && r.body;
    });
    const byId = Object.fromEntries(list.map((s) => [s.id, s]));
    assert.equal(byId["web-1"].name, "Web 1");
    assert.equal(byId["db-1"].name, "Database");
    assert.equal(byId["db-1"].overrides, 1);
  });

  it("runs actions", async () => {
    client.handle("restart", async (req) => {
      req.print("stopping\n");
      await sleep(20);
      req.print("starting\n");
      return "restarted by " + req.by;
    });
    client.handle("say", (req) => `${req.scope} said ${req.param("text")}`);
    client.handle("fail", () => {
      throw new Error("boom");
    });
    const run = async (id, body = {}) => {
      const r = await srv.call("POST", `/ui/api/apps/${SLUG}/actions/${id}`, body);
      assert.equal(r.status, 202, JSON.stringify(r.body));
      return eventually(`run ${id}`, async () => {
        const runs = (await srv.call("GET", `/ui/api/apps/${SLUG}/runs`)).body;
        const x = runs.find((x) => x.id === r.body.id);
        return x && x.status !== "running" && x;
      });
    };
    let r = await run("restart");
    assert.equal(r.status, "ok");
    assert.equal(r.message, "restarted by manti");
    assert.equal(r.results[0].instance, "ts-a");
    assert.equal(r.results[0].output, "stopping\nstarting\n");
    r = await run("say", { scope: "web-1", params: { text: "hi" } });
    assert.equal(r.status, "ok");
    assert.equal(r.message, "web-1 said hi");
    r = await run("fail");
    assert.equal(r.status, "error");
    assert.equal(r.results[0].message, "boom");
    r = await run("nohandler");
    assert.equal(r.status, "error");
    assert.match(r.results[0].message, /no handler for nohandler/);
  });

  it("sends metrics", async () => {
    client.gauge("players", 42);
    client.count("commands.run");
    client.count("commands.run", 2);
    const series = await eventually("metrics stored", async () => {
      const r = await srv.call("GET", `/ui/api/apps/${SLUG}/metrics`);
      const s = r.body?.series ?? [];
      return s.length >= 2 && s;
    });
    const byName = Object.fromEntries(series.map((s) => [s.name, s]));
    assert.equal(byName.players.last, 42);
    assert.equal(byName["commands.run"].last, 3);
  });

  it("keeps a 0600 cache with scoped overrides that a new client starts from", async () => {
    const st = statSync(cachePath);
    assert.equal(st.mode & 0o777, 0o600);
    const cf = JSON.parse(readFileSync(cachePath, "utf8"));
    assert.equal(cf.rev, client.rev);
    assert.equal(cf.values.prefix, "!!");
    assert.deepEqual(cf.scoped, { "db-1": { volume: 90 } });

    const seen2 = [];
    const b = new Client({ url: srv.base, key, instance: "ts-b", cachePath: join(srv.dir, "cache-b.json"), logger: quietLogger(), webSocket: spyFactory(seen2), minBackoffMs: 50 });
    b.start();
    await b.ready(5000);
    await b.close();
    const revB = b.rev;
    // Change while b is down; a new client from b's cache catches up with "changes".
    await srv.call("PATCH", `/ui/api/apps/${SLUG}/values`, { values: { prefix: "#" } });
    const seen3 = [];
    const c = new Client({ url: srv.base, key, instance: "ts-b", cachePath: join(srv.dir, "cache-b.json"), logger: quietLogger(), webSocket: spyFactory(seen3), minBackoffMs: 50 });
    assert.equal(c.rev, revB, "cache loaded before start");
    assert.equal(c.get("prefix"), "!!");
    assert.equal(c.getFor("db-1", "volume"), 90);
    c.start();
    await c.ready(5000);
    assert.equal(c.get("prefix"), "#");
    assert.deepEqual(seen3.slice(0, 2), ["changes", "ready"]);
    await c.close();
  });

  it("reconnects after a server restart and picks up changes made meanwhile", async () => {
    // A second instance with a long backoff, so the change below lands while it is offline.
    const seenR = [];
    const r = new Client({ url: srv.base, key, instance: "ts-r", logger: quietLogger(), webSocket: spyFactory(seenR), minBackoffMs: 2500, maxBackoffMs: 4000 });
    const rChanges = [];
    r.onChange((k) => rChanges.push(k));
    r.start();
    await r.ready(5000);
    const states = [];
    const off = client.onStateChange((s) => states.push(s));
    await srv.restart();
    await eventually("offline seen", () => r.state === "offline");
    seenR.length = 0;
    let res = await srv.call("PATCH", `/ui/api/apps/${SLUG}/values`, { values: { prefix: "re" } });
    if (res.status === 401) {
      await srv.login();
      res = await srv.call("PATCH", `/ui/api/apps/${SLUG}/values`, { values: { prefix: "re" } });
    }
    assert.equal(res.status, 200);
    await eventually("main client back with the change", () => client.state === "online" && client.get("prefix") === "re", 15000);
    assert.ok(states.includes("offline"));
    await eventually("slow client back with the change", () => r.state === "online" && r.get("prefix") === "re", 15000);
    assert.deepEqual(seenR.slice(0, 2), ["changes", "ready"], "caught up from last_rev, not a snapshot");
    assert.deepEqual(rChanges.at(-1), ["prefix"]);
    off();
    await r.close();
  });

  it("slows down when the key is rejected", async () => {
    const logs = [];
    const bad = new Client({ url: srv.base, key: "ayk_nope_x", logger: quietLogger(logs), minBackoffMs: 50, maxBackoffMs: 60000 });
    bad.start();
    await assert.rejects(bad.ready(1500), TimeoutError);
    await bad.close();
    assert.ok(logs.some((l) => l.includes("API key rejected")), logs.join("\n"));
    const attempts = logs.filter((l) => l.includes("retrying")).length;
    assert.equal(attempts, 1, "waits maxBackoff after a rejected key");
  });

  it("closes cleanly", async () => {
    await client.close();
    assert.equal(client.state === "online" || client.state === "offline", true);
    await assert.rejects(client.set({ prefix: "z" }), OfflineError);
  });
});
