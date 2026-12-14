import type {
  Action,
  ActionHandler,
  ActionRequest,
  ClientOptions,
  JSONValue,
  Logger,
  Panel,
  Schema,
  Scope,
  ScopeInfo,
  State,
  Unsubscribe,
  WebSocketFactory,
  WebSocketLike,
} from "./types.js";
import { defaultInstance, fsAsync, fsSync, unref, type FsLike } from "./runtime.js";

/** The WebSocket subprotocol. */
export const SUBPROTOCOL = "ayar.v1";
/** The SDK version sent in hello. */
export const VERSION = "ts/0.1.0";

/** Thrown by set, setFor and reportScopes when the client is not connected. */
export class OfflineError extends Error {
  constructor() {
    super("ayar: not connected to the settings server");
    this.name = "OfflineError";
  }
}

/** Thrown by set and setFor when the server rejects values. */
export class SetError extends Error {
  /** Per-key reasons. */
  readonly errors: Record<string, string>;
  constructor(errors: Record<string, string> | undefined, message: string | undefined) {
    const errs = errors ?? {};
    super(
      message
        ? "ayar: " + message
        : "ayar: rejected: " +
            Object.entries(errs)
              .map(([k, v]) => `${k}: ${v}`)
              .join("; "),
    );
    this.name = "SetError";
    this.errors = errs;
  }
}

/** Thrown by ready() when it gives up waiting. */
export class TimeoutError extends Error {
  constructor(what: string) {
    super("ayar: timed out waiting for " + what);
    this.name = "TimeoutError";
  }
}

// One protocol message; t says which fields are used.
interface Item {
  scope?: string;
  key: string;
  value: JSONValue;
}
interface Message {
  t: string;
  rev?: number;
  from?: number | null;
  last_rev?: number;
  schema?: unknown;
  sdk?: string;
  instance?: string;
  values?: Record<string, JSONValue>;
  items?: Item[];
  by?: string;
  errors?: Record<string, string>;
  id?: string;
  code?: string;
  message?: string;
  points?: { name: string; value: number; ts?: number }[];
  scoped?: Record<string, Record<string, JSONValue>>;
  scope?: string;
  scopes?: ScopeInfo[];
  action?: string;
  params?: Record<string, JSONValue>;
  ok?: boolean;
  output?: string;
}

type Values = Record<string, JSONValue>;
type Scoped = Record<string, Values>;

interface Pending {
  resolve: (m: Message) => void;
  reject: (e: Error) => void;
  timer: ReturnType<typeof setTimeout>;
}

interface Session {
  ws: WebSocketLike;
  opened: boolean;
  synced: boolean;
  resync: boolean;
  fatal: boolean;
  dialTimer?: ReturnType<typeof setTimeout>;
}

const FATAL_CODES = new Set(["key_revoked", "schema_invalid", "app_deleted"]);
const WS_OPEN = 1;

/** Converts https://host or wss://host/... to the WebSocket address, like the Go SDK. */
export function wsURL(raw: string): string {
  let u: URL;
  try {
    u = new URL(raw);
  } catch {
    throw new Error(`ayar: bad URL ${JSON.stringify(raw)}`);
  }
  if (!u.host) throw new Error(`ayar: bad URL ${JSON.stringify(raw)}`);
  switch (u.protocol) {
    case "http:":
      u.protocol = "ws:";
      break;
    case "https:":
      u.protocol = "wss:";
      break;
    case "ws:":
    case "wss:":
      break;
    default:
      throw new Error("ayar: URL scheme must be ws, wss, http or https");
  }
  if (u.pathname === "" || u.pathname === "/") u.pathname = "/v1/ws";
  return u.toString();
}

// Same text for equal JSON, whatever the key order.
function canon(v: unknown): string {
  if (v === undefined) return "";
  if (v === null || typeof v !== "object") return JSON.stringify(v);
  if (Array.isArray(v)) return "[" + v.map(canon).join(",") + "]";
  const o = v as Record<string, unknown>;
  return (
    "{" +
    Object.keys(o)
      .sort()
      .map((k) => JSON.stringify(k) + ":" + canon(o[k]))
      .join(",") +
    "}"
  );
}

function clone<T>(v: T): T {
  if (v === null || typeof v !== "object") return v;
  return typeof structuredClone === "function" ? structuredClone(v) : (JSON.parse(JSON.stringify(v)) as T);
}

function has(o: object | undefined, k: string): boolean {
  return o !== undefined && Object.prototype.hasOwnProperty.call(o, k);
}

const defaultLogger: Logger = {
  debug: () => {},
  info: (msg, ...a) => console.info("[ayar] " + msg, ...a),
  warn: (msg, ...a) => console.warn("[ayar] " + msg, ...a),
  error: (msg, ...a) => console.error("[ayar] " + msg, ...a),
};

const defaultFactory: WebSocketFactory = (url, opts) => {
  const WS = (globalThis as { WebSocket?: new (url: string, init?: unknown) => WebSocketLike }).WebSocket;
  if (!WS) {
    throw new Error("ayar: no global WebSocket (needs Node 22+, Bun or Deno); pass options.webSocket");
  }
  return new WS(url, { protocols: opts.protocols, headers: opts.headers });
};

/**
 * Client holds one WebSocket connection to the settings server and keeps the
 * app's values in sync. Call start() to connect; it reconnects with jittered
 * exponential backoff and catches up from the last applied revision.
 */
export class Client {
  private readonly opts: ClientOptions;
  private readonly url: string;
  private readonly log: Logger;
  private readonly instance: string;
  private readonly minBackoff: number;
  private readonly maxBackoff: number;
  private readonly hello: Message;

  private vals: Values = {};
  private scopedVals: Scoped = {};
  private revision = 0;
  private st: State = "connecting";
  private everReady = false;

  private changeLs: ((keys: string[]) => void)[] = [];
  private scopeLs: ((scope: string, keys: string[]) => void)[] = [];
  private stateLs: ((s: State) => void)[] = [];
  private handlers = new Map<string, ActionHandler>();

  private started = false;
  private closed = false;
  private session: Session | null = null;
  private backoff: number;
  private retryTimer?: ReturnType<typeof setTimeout>;
  private metricsTimer?: ReturnType<typeof setInterval>;
  private pending = new Map<string, Pending>();
  private seq = 0;
  private gauges = new Map<string, number>();
  private counts = new Map<string, number>();
  private cacheLoaded = false;

  private readyPromise: Promise<void>;
  private resolveReady!: () => void;
  private rejectReady!: (e: Error) => void;
  private closeWaiters: (() => void)[] = [];

  constructor(opts: ClientOptions) {
    if (!opts.key) throw new Error("ayar: key is required");
    this.opts = { ...opts };
    this.url = wsURL(opts.url);
    this.log = opts.logger ?? defaultLogger;
    this.instance = opts.instance || defaultInstance();
    this.minBackoff = opts.minBackoffMs && opts.minBackoffMs > 0 ? opts.minBackoffMs : 1000;
    this.maxBackoff = opts.maxBackoffMs && opts.maxBackoffMs > 0 ? opts.maxBackoffMs : 30000;
    this.backoff = this.minBackoff;
    this.hello = { t: "hello", sdk: VERSION, instance: this.instance };
    const schema = withExtras(opts.schema, opts.dashboard, opts.scope, opts.actions);
    if (schema) this.hello.schema = schema;
    this.readyPromise = new Promise<void>((res, rej) => {
      this.resolveReady = res;
      this.rejectReady = rej;
    });
    this.readyPromise.catch(() => {});
    const fs = fsSync();
    if (opts.cachePath && fs) this.loadCache(fs);
  }

  /** Starts connecting in the background. Calling it again does nothing. */
  start(): this {
    if (this.started || this.closed) return this;
    this.started = true;
    const every = this.opts.metricsEveryMs && this.opts.metricsEveryMs > 0 ? this.opts.metricsEveryMs : 5000;
    this.metricsTimer = setInterval(() => {
      try {
        this.flushMetrics();
      } catch {
        // offline: samples stay for the next try
      }
    }, every);
    unref(this.metricsTimer);
    if (this.opts.cachePath && !this.cacheLoaded) {
      void fsAsync().then((fs) => {
        if (fs && !this.cacheLoaded && this.revision === 0) this.loadCache(fs);
        if (!this.closed) this.connect();
      });
    } else {
      this.connect();
    }
    return this;
  }

  /**
   * Resolves after the first successful sync with the server. With a
   * timeout it rejects with TimeoutError when that takes longer.
   */
  ready(timeoutMs?: number): Promise<void> {
    if (timeoutMs === undefined || this.everReady) return this.readyPromise;
    return new Promise<void>((res, rej) => {
      const t = setTimeout(() => rej(new TimeoutError("the settings server")), timeoutMs);
      this.readyPromise.then(
        () => {
          clearTimeout(t);
          res();
        },
        (e: Error) => {
          clearTimeout(t);
          rej(e);
        },
      );
    });
  }

  /** Sends pending metrics, disconnects and stops reconnecting. */
  async close(): Promise<void> {
    if (this.closed) return;
    this.closed = true;
    clearTimeout(this.retryTimer);
    clearInterval(this.metricsTimer);
    try {
      this.flushMetrics();
    } catch {
      // offline
    }
    this.rejectReady(new Error("ayar: client closed"));
    const s = this.session;
    if (s && s.ws.readyState <= WS_OPEN) {
      const done = new Promise<void>((res) => {
        this.closeWaiters.push(res);
        unref(setTimeout(res, 2000));
      });
      try {
        s.ws.close(1000, "closing");
      } catch {
        // ignore
      }
      await done;
    }
    this.endSession(s);
  }

  /** The connection state. */
  get state(): State {
    return this.st;
  }

  /** The last revision applied. */
  get rev(): number {
    return this.revision;
  }

  /** The name this process sends as its instance. */
  get instanceName(): string {
    return this.instance;
  }

  /** Calls fn whenever the state changes. */
  onStateChange(fn: (state: State) => void): Unsubscribe {
    return addListener(this.stateLs, fn);
  }

  /**
   * Returns a key's value, or def when the key has none (then the schema's
   * default, if a schema was given).
   */
  get<T = JSONValue>(key: string, def?: T): T {
    if (has(this.vals, key)) return clone(this.vals[key]) as T;
    if (def !== undefined) return def;
    return this.schemaDefault(key) as T;
  }

  /** A copy of every value. */
  values<T extends Record<string, unknown> = Record<string, JSONValue>>(): T {
    return clone(this.vals) as unknown as T;
  }

  /** A key's value for a scope: its override if it has one, otherwise the global value. */
  getFor<T = JSONValue>(scope: string, key: string, def?: T): T {
    const o = this.scopedVals[scope];
    if (has(o, key)) return clone(o![key]) as T;
    return this.get<T>(key, def);
  }

  /** Every value as one scope sees it. */
  valuesFor<T extends Record<string, unknown> = Record<string, JSONValue>>(scope: string): T {
    return clone({ ...this.vals, ...(this.scopedVals[scope] ?? {}) }) as unknown as T;
  }

  /** The overrides of one scope (only the keys it overrides). */
  overrides(scope: string): Values;
  /** Every scope's overrides. */
  overrides(): Scoped;
  overrides(scope?: string): Values | Scoped {
    if (scope === undefined) return clone(this.scopedVals);
    return clone(this.scopedVals[scope] ?? {});
  }

  /** The scopes that override anything, sorted. */
  scopesWithOverrides(): string[] {
    return Object.keys(this.scopedVals).sort();
  }

  /** Calls fn with the keys that changed after each applied revision that changed global values. */
  onChange(fn: (keys: string[]) => void): Unsubscribe {
    return addListener(this.changeLs, fn);
  }

  /**
   * Calls fn when what a scope sees changes: its overrides, or a global value
   * it doesn't override (for scopes that have overrides).
   */
  onScopeChange(fn: (scope: string, keys: string[]) => void): Unsubscribe {
    return addListener(this.scopeLs, fn);
  }

  /** Changes the app's own settings in one revision. The change also comes back as a normal update. */
  set(values: Record<string, unknown>): Promise<number> {
    return this.sendSet("", values);
  }

  /** Sets overrides for one scope. A null value removes that override. */
  setFor(scope: string, values: Record<string, unknown>): Promise<number> {
    if (!scope) return Promise.reject(new Error("ayar: setFor needs a scope"));
    return this.sendSet(scope, values);
  }

  private sendSet(scope: string, values: Record<string, unknown>): Promise<number> {
    const s = this.session;
    if (!s || !s.opened || this.st !== "online") return Promise.reject(new OfflineError());
    let raw: Values;
    try {
      raw = JSON.parse(JSON.stringify(values)) as Values;
    } catch (e) {
      return Promise.reject(e instanceof Error ? e : new Error(String(e)));
    }
    const id = String(++this.seq);
    const timeout = this.opts.setTimeoutMs && this.opts.setTimeoutMs > 0 ? this.opts.setTimeoutMs : 10000;
    return new Promise<number>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new TimeoutError("set_result"));
      }, timeout);
      this.pending.set(id, {
        timer,
        reject,
        resolve: (m) => {
          if ((m.errors && Object.keys(m.errors).length > 0) || m.message) {
            reject(new SetError(m.errors, m.message));
          } else {
            resolve(m.rev ?? 0);
          }
        },
      });
      const msg: Message = { t: "set", id, values: raw };
      if (scope) msg.scope = scope;
      if (!this.write(s, msg)) {
        clearTimeout(timer);
        this.pending.delete(id);
        reject(new OfflineError());
      }
    });
  }

  /**
   * Tells the dashboard which scopes exist and their names, so they can be
   * picked there. Safe to call again whenever the list changes.
   */
  async reportScopes(scopes: ScopeInfo[]): Promise<void> {
    const s = this.session;
    if (!s || !s.opened) throw new OfflineError();
    for (let i = 0; i < scopes.length; i += 500) {
      const chunk = scopes.slice(i, i + 500).map((x) => (x.name ? { id: x.id, name: x.name } : { id: x.id }));
      if (!this.write(s, { t: "scopes", scopes: chunk })) throw new OfflineError();
    }
  }

  /** Registers what an action does. Actions without a handler answer that this instance has none. */
  handle(action: string, fn: ActionHandler): Unsubscribe {
    this.handlers.set(action, fn);
    return () => {
      if (this.handlers.get(action) === fn) this.handlers.delete(action);
    };
  }

  private async runAction(m: Message): Promise<void> {
    const name = m.action ?? "";
    const fn = this.handlers.get(name);
    let output = "";
    const params = m.params ?? {};
    const req: ActionRequest = {
      action: name,
      scope: m.scope ?? "",
      params,
      by: m.by ?? "",
      print: (...args: unknown[]) => {
        output += args.map((a) => (typeof a === "string" ? a : canonOrString(a))).join(" ");
      },
      param: <T = JSONValue>(key: string) => (has(params, key) ? (params[key] as T) : undefined),
    };
    let ok = false;
    let msg = "";
    if (!fn) {
      msg = "this instance has no handler for " + name;
    } else {
      try {
        const r = await fn(req);
        msg = typeof r === "string" ? r : "";
        ok = true;
      } catch (e) {
        msg = e instanceof Error ? e.message : String(e);
      }
    }
    const s = this.session;
    if (!s || !s.opened) {
      this.log.warn("action finished while offline; result lost", { action: name });
      return;
    }
    const res: Message = { t: "action_result", id: m.id, ok };
    if (msg) res.message = msg;
    if (output) res.output = output;
    this.write(s, res);
  }

  /** Records the current value of something (memory, queue length, players online). */
  gauge(name: string, value: number): void {
    this.gauges.set(name, value);
  }

  /** Adds to a counter (commands run, errors). The sum since the last send goes out. */
  count(name: string, n = 1): void {
    this.counts.set(name, (this.counts.get(name) ?? 0) + n);
  }

  /** Sends pending samples now. Throws OfflineError (keeping the samples) when not connected. */
  flushMetrics(): void {
    if (this.gauges.size === 0 && this.counts.size === 0) return;
    const s = this.session;
    if (!s || !s.opened || this.st !== "online") throw new OfflineError();
    const ts = Date.now();
    const points: { name: string; value: number; ts: number }[] = [];
    for (const [name, value] of this.gauges) points.push({ name, value, ts });
    for (const [name, value] of this.counts) points.push({ name, value, ts });
    const counts = this.counts;
    this.gauges = new Map();
    this.counts = new Map();
    for (let i = 0; i < points.length; i += 1000) {
      if (!this.write(s, { t: "metrics", points: points.slice(i, i + 1000) })) {
        for (const [n, v] of counts) this.counts.set(n, (this.counts.get(n) ?? 0) + v);
        throw new OfflineError();
      }
    }
  }

  private setState(s: State): void {
    if (this.st === s) return;
    this.st = s;
    this.log.info("settings connection", { state: s });
    for (const l of [...this.stateLs]) safeCall(this.log, () => l(s));
  }

  private connect(): void {
    if (this.closed) return;
    const factory = this.opts.webSocket ?? defaultFactory;
    let ws: WebSocketLike;
    try {
      ws = factory(this.url, {
        protocols: [SUBPROTOCOL],
        headers: { Authorization: "Bearer " + this.opts.key },
      });
    } catch (e) {
      this.log.error("could not open WebSocket", { err: String(e) });
      this.scheduleRetry(false, false, e);
      return;
    }
    const s: Session = { ws, opened: false, synced: false, resync: false, fatal: false };
    this.session = s;
    s.dialTimer = setTimeout(() => {
      if (!s.opened) {
        try {
          ws.close();
        } catch {
          // ignore
        }
        finish();
      }
    }, 15000);
    ws.onopen = () => {
      clearTimeout(s.dialTimer);
      if (this.session !== s) return;
      s.opened = true;
      this.write(s, { ...this.hello, last_rev: this.revision });
    };
    ws.onmessage = (ev) => {
      if (this.session !== s) return;
      let m: Message;
      try {
        m = JSON.parse(dataText(ev.data)) as Message;
      } catch {
        this.log.warn("unreadable message from the settings server");
        return;
      }
      try {
        this.handleMessage(s, m);
      } catch (e) {
        this.log.error("handling message", { t: m.t, err: String(e) });
      }
    };
    // Some runtimes fire only "error" (no "close") when the handshake fails,
    // so both end the session, once.
    let ended = false;
    const finish = (code?: number, why?: string) => {
      clearTimeout(s.dialTimer);
      for (const w of this.closeWaiters.splice(0)) w();
      if (ended) return;
      ended = true;
      if (this.session !== s) return;
      const opened = s.opened;
      this.endSession(s);
      if (this.closed) return;
      if (!opened) {
        // The handshake failed; a 401 is only visible over plain HTTP.
        void this.keyRejected().then((rejected) => {
          if (rejected) s.fatal = true;
          this.scheduleRetry(s.synced, s.fatal, rejected ? "API key rejected" : "could not connect");
        });
        return;
      }
      const reason = s.resync ? "revision gap, resyncing" : why ? `${code} ${why}` : `connection closed (${code ?? "?"})`;
      this.scheduleRetry(s.synced, s.fatal, reason, s.resync);
    };
    ws.onerror = () => {
      if (!s.opened) {
        finish();
        return;
      }
      try {
        ws.close();
      } catch {
        // ignore
      }
      unref(setTimeout(() => finish(), 3000));
    };
    ws.onclose = (ev) => finish(ev?.code, ev?.reason);
  }

  private endSession(s: Session | null): void {
    if (!s) return;
    if (this.session === s) this.session = null;
    s.opened = false;
    for (const [id, p] of this.pending) {
      clearTimeout(p.timer);
      p.reject(new OfflineError());
      this.pending.delete(id);
    }
  }

  private scheduleRetry(synced: boolean, fatal: boolean, err: unknown, resync = false): void {
    if (this.closed) return;
    if (this.everReady) this.setState("offline");
    if (synced) this.backoff = this.minBackoff;
    if (resync) {
      this.connect();
      return;
    }
    if (fatal) this.backoff = this.maxBackoff;
    const wait = this.backoff + Math.floor(Math.random() * (this.backoff / 2 + 1));
    this.log.warn("settings server unreachable, retrying", { err: String(err), inMs: wait });
    this.retryTimer = setTimeout(() => this.connect(), wait);
    this.backoff = Math.min(this.backoff * 2, this.maxBackoff);
  }

  // Probes the HTTP API with the key after a failed handshake.
  private async keyRejected(): Promise<boolean> {
    const f = (globalThis as { fetch?: (u: string, i: unknown) => Promise<{ status: number }> }).fetch;
    if (typeof f !== "function") return false;
    const u = new URL(this.url);
    if (!u.pathname.endsWith("/v1/ws")) return false;
    u.protocol = u.protocol === "wss:" ? "https:" : "http:";
    u.pathname = u.pathname.slice(0, -"/v1/ws".length) + "/v1/settings";
    try {
      const ctl = typeof AbortController === "function" ? new AbortController() : undefined;
      const t = setTimeout(() => ctl?.abort(), 5000);
      const r = await f(u.toString(), {
        headers: { Authorization: "Bearer " + this.opts.key },
        signal: ctl?.signal,
      });
      clearTimeout(t);
      return r.status === 401;
    } catch {
      return false;
    }
  }

  private write(s: Session, m: Message): boolean {
    if (!s.opened || s.ws.readyState !== WS_OPEN) return false;
    try {
      s.ws.send(JSON.stringify(m));
      return true;
    } catch {
      return false;
    }
  }

  private handleMessage(s: Session, m: Message): void {
    switch (m.t) {
      case "snapshot":
        this.apply(s, m.rev ?? 0, m.values ?? {}, m.scoped ?? {}, [], true);
        break;
      case "changes": {
        const rev = m.rev ?? 0;
        if (rev <= this.revision) return; // already applied
        if (m.from !== undefined && m.from !== null && m.from !== this.revision) {
          s.resync = true;
          s.ws.close(1000, "resync");
          return;
        }
        const vals: Values = {};
        const scoped: Item[] = [];
        for (const it of m.items ?? []) {
          if (it.scope) scoped.push(it);
          else vals[it.key] = it.value;
        }
        this.apply(s, rev, vals, {}, scoped, false);
        break;
      }
      case "ready":
        s.synced = true;
        this.setState("online");
        if (!this.everReady) {
          this.everReady = true;
          this.resolveReady();
        }
        break;
      case "set_result": {
        const p = m.id !== undefined ? this.pending.get(m.id) : undefined;
        if (p) {
          clearTimeout(p.timer);
          this.pending.delete(m.id!);
          p.resolve(m);
        }
        break;
      }
      case "action":
        void this.runAction(m);
        break;
      case "error":
        this.log.error("settings server error", { code: m.code, msg: m.message });
        if (m.code && FATAL_CODES.has(m.code)) s.fatal = true;
        break;
    }
  }

  private apply(s: Session, rev: number, vals: Values, snapScoped: Scoped, items: Item[], full: boolean): void {
    const scopeChanged = this.applyScoped(snapScoped, items, full);
    const old = this.vals;
    const next: Values = full ? {} : { ...old };
    const changed: string[] = [];
    for (const [k, v] of Object.entries(vals)) {
      next[k] = v;
      if (!has(old, k) || canon(old[k]) !== canon(v)) changed.push(k);
    }
    this.vals = next;
    this.revision = rev;
    this.saveCache();

    if (changed.length > 0) {
      for (const l of [...this.changeLs]) safeCall(this.log, () => l([...changed]));
      // A global change also changes every scope that doesn't override it.
      for (const scope of Object.keys(this.scopedVals)) {
        const keys = changed.filter((k) => !has(this.scopedVals[scope], k));
        if (keys.length > 0) addKeys(scopeChanged, scope, keys);
      }
    }
    for (const [scope, keys] of scopeChanged) {
      for (const l of [...this.scopeLs]) safeCall(this.log, () => l(scope, [...keys]));
    }
    this.write(s, { t: "ack", rev });
  }

  // Updates overrides and returns the keys that changed per scope.
  private applyScoped(snap: Scoped, items: Item[], full: boolean): Map<string, Set<string>> {
    const changed = new Map<string, Set<string>>();
    if (full) {
      const old = this.scopedVals;
      const next: Scoped = {};
      for (const [scope, vals] of Object.entries(snap)) {
        next[scope] = { ...vals };
        for (const [k, v] of Object.entries(vals)) {
          if (!has(old[scope], k) || canon(old[scope]![k]) !== canon(v)) addKeys(changed, scope, [k]);
        }
      }
      for (const [scope, vals] of Object.entries(old)) {
        for (const k of Object.keys(vals)) {
          if (!has(next[scope], k)) addKeys(changed, scope, [k]);
        }
      }
      this.scopedVals = next;
      return changed;
    }
    const next: Scoped = { ...this.scopedVals };
    for (const it of items) {
      const scope = it.scope!;
      if (it.value === null || it.value === undefined) {
        if (has(next[scope], it.key)) {
          const o = { ...next[scope] };
          delete o[it.key];
          if (Object.keys(o).length === 0) delete next[scope];
          else next[scope] = o;
          addKeys(changed, scope, [it.key]);
        }
        continue;
      }
      const cur = next[scope];
      if (!has(cur, it.key) || canon(cur![it.key]) !== canon(it.value)) {
        next[scope] = { ...(cur ?? {}), [it.key]: it.value };
        addKeys(changed, scope, [it.key]);
      }
    }
    this.scopedVals = next;
    return changed;
  }

  private loadCache(fs: FsLike): void {
    this.cacheLoaded = true;
    const path = this.opts.cachePath!;
    let text: string;
    try {
      text = fs.readFileSync(path, "utf8");
    } catch (e) {
      if ((e as { code?: string }).code !== "ENOENT") {
        this.log.warn("ignoring settings cache", { err: String(e) });
      }
      return;
    }
    try {
      const cf = JSON.parse(text) as { rev?: number; values?: Values; scoped?: Scoped };
      this.vals = cf.values ?? {};
      this.scopedVals = cf.scoped ?? {};
      this.revision = typeof cf.rev === "number" ? cf.rev : 0;
    } catch (e) {
      this.log.warn("ignoring settings cache", { err: String(e) });
    }
  }

  private saveCache(): void {
    const path = this.opts.cachePath;
    if (!path) return;
    const fs = fsSync();
    if (!fs) return;
    const body: { rev: number; values: Values; scoped?: Scoped } = { rev: this.revision, values: this.vals };
    if (Object.keys(this.scopedVals).length > 0) body.scoped = this.scopedVals;
    const tmp = `${path}.${Math.random().toString(36).slice(2)}.tmp`;
    try {
      fs.writeFileSync(tmp, JSON.stringify(body, null, 2) + "\n", { mode: 0o600, flag: "wx" });
      fs.chmodSync(tmp, 0o600);
      fs.renameSync(tmp, path);
    } catch (e) {
      try {
        fs.unlinkSync(tmp);
      } catch {
        // gone already
      }
      this.log.warn("could not write settings cache", { err: String(e) });
    }
  }

  private schemaDefault(key: string): JSONValue | undefined {
    for (const sec of this.opts.schema?.sections ?? []) {
      for (const f of sec.fields ?? []) {
        if (f.key === key) return clone(f.default);
      }
    }
    return undefined;
  }
}

/** withExtras adds the dashboard, scope and actions to a schema document, like the Go SDK. */
function withExtras(schema: Schema | undefined, dashboard?: Panel[], scope?: Scope, actions?: Action[]): Schema | undefined {
  if (!schema) return undefined;
  const out: Schema = { ...schema };
  if (dashboard && dashboard.length > 0) out.dashboard = { panels: dashboard };
  if (scope) out.scope = scope;
  if (actions && actions.length > 0) out.actions = actions;
  return out;
}

function addListener<F>(list: F[], fn: F): Unsubscribe {
  list.push(fn);
  return () => {
    const i = list.indexOf(fn);
    if (i >= 0) list.splice(i, 1);
  };
}

function addKeys(m: Map<string, Set<string>>, scope: string, keys: string[]): void {
  let set = m.get(scope);
  if (!set) m.set(scope, (set = new Set()));
  for (const k of keys) set.add(k);
}

function safeCall(log: Logger, fn: () => void): void {
  try {
    fn();
  } catch (e) {
    log.error("listener threw", { err: String(e) });
  }
}

function canonOrString(v: unknown): string {
  try {
    return v instanceof Error ? v.message : typeof v === "object" ? JSON.stringify(v) : String(v);
  } catch {
    return String(v);
  }
}

function dataText(d: unknown): string {
  if (typeof d === "string") return d;
  if (d instanceof ArrayBuffer) return new TextDecoder().decode(d);
  if (ArrayBuffer.isView(d)) return new TextDecoder().decode(d);
  return String(d);
}
