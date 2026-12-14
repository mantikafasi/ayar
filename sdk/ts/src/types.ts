/** Any JSON value. */
export type JSONValue = string | number | boolean | null | JSONValue[] | { [key: string]: JSONValue };

/** Connection state, like the Go SDK's State. */
export type State = "connecting" | "online" | "offline";

/** Logger receives the client's log lines. console fits. */
export interface Logger {
  debug?(msg: string, ...args: unknown[]): void;
  info(msg: string, ...args: unknown[]): void;
  warn(msg: string, ...args: unknown[]): void;
  error(msg: string, ...args: unknown[]): void;
}

/**
 * Scope says what settings can be overridden per: a server, host, tenant,
 * region, anything with an id. Fields with `"scoped": true` in the schema can
 * then have a different value for each scope.
 */
export interface Scope {
  /** One of them, e.g. "Server" or "Host". */
  label: string;
  /** E.g. "Servers". */
  plural?: string;
  help?: string;
}

/** ScopeInfo names one scope for reportScopes. */
export interface ScopeInfo {
  id: string;
  name?: string;
}

/** ActionField is one input of an action. */
export interface ActionField {
  key: string;
  /** Any setting type: "string", "int", "bool", "enum", "text"... */
  type: string;
  label?: string;
  help?: string;
  default?: JSONValue;
  required?: boolean;
  options?: string[];
  min?: number;
  max?: number;
  placeholder?: string;
  widget?: string;
}

/** Action is a button on the app's page; register what it does with client.handle. */
export interface Action {
  id: string;
  label?: string;
  help?: string;
  /** Question asked before running. */
  confirm?: string;
  danger?: boolean;
  /** Run for one scope, picked when pressed. */
  scoped?: boolean;
  /** "one" (default) or "all" instances. */
  target?: "one" | "all";
  /** "edit" (default) or "manage". */
  access?: "edit" | "manage";
  /** Default "60s". */
  timeout?: string;
  /** Inputs asked for when pressed. */
  fields?: ActionField[];
}

/** Panel is one chart on the app's Stats tab. */
export interface Panel {
  title?: string;
  metric?: string;
  /** Several series on one chart. */
  metrics?: string[];
  type?: "line" | "area" | "bar" | "stat" | "gauge";
  agg?: "avg" | "min" | "max" | "sum" | "count" | "last" | "rate";
  unit?: string;
  min?: number;
  max?: number;
  /** 1-3 grid columns. */
  width?: number;
}

/** One field of the schema. See the schema reference for every property. */
export interface SchemaField {
  key: string;
  type: string;
  label?: string;
  help?: string;
  default?: JSONValue;
  required?: boolean;
  restart?: boolean;
  readonly?: boolean;
  scoped?: boolean;
  placeholder?: string;
  unit?: string;
  widget?: string;
  show_if?: { key: string; equals: JSONValue };
  [prop: string]: unknown;
}

export interface SchemaSection {
  id: string;
  label?: string;
  description?: string;
  collapsed?: boolean;
  fields: SchemaField[];
  [prop: string]: unknown;
}

/** The schema document sent in hello. */
export interface Schema {
  app?: string;
  sections: SchemaSection[];
  dashboard?: { panels: Panel[] };
  scope?: Scope;
  actions?: Action[];
  [prop: string]: unknown;
}

/** A minimal WebSocket as Node 22+, Bun, Deno and browsers provide it. */
export interface WebSocketLike {
  readonly readyState: number;
  readonly protocol?: string;
  send(data: string): void;
  close(code?: number, reason?: string): void;
  onopen: ((ev: unknown) => void) | null;
  onmessage: ((ev: { data: unknown }) => void) | null;
  onclose: ((ev: { code?: number; reason?: string }) => void) | null;
  onerror: ((ev: unknown) => void) | null;
}

/**
 * Makes a WebSocket. The default uses the global WebSocket with
 * `{protocols, headers}`. For the `ws` package on older Node:
 * `(url, o) => new WS(url, o.protocols, { headers: o.headers })`.
 */
export type WebSocketFactory = (
  url: string,
  opts: { protocols: string[]; headers: Record<string, string> },
) => WebSocketLike;

export interface ClientOptions {
  /** Server address: wss://host/v1/ws, or just https://host. */
  url: string;
  /** The app's API key from the dashboard. */
  key: string;
  /** Names this process, e.g. "shard-0". Defaults to hostname-pid. */
  instance?: string;
  /**
   * The full schema, sent in hello. Without it the server keeps whatever
   * schema it has (and scope, actions and dashboard are not sent).
   */
  schema?: Schema;
  /** Lets fields with `"scoped": true` be overridden per scope. */
  scope?: Scope;
  /** Buttons on the app's page; register handlers with client.handle. */
  actions?: Action[];
  /** Lays out the Stats tab. */
  dashboard?: Panel[];
  /**
   * Stores the last values (secrets included, in plain text, mode 0600) so
   * the app can start while the server is down. Needs node:fs.
   */
  cachePath?: string;
  /** Defaults to console. */
  logger?: Logger;
  /** Reconnect delay bounds (default 1000 and 30000 ms). */
  minBackoffMs?: number;
  maxBackoffMs?: number;
  /** How often gauge and count samples are sent (default 5000 ms). */
  metricsEveryMs?: number;
  /** How long set and setFor wait for an answer (default 10000 ms). */
  setTimeoutMs?: number;
  /** Override how the WebSocket is made. */
  webSocket?: WebSocketFactory;
}

/** One press of an action button. */
export interface ActionRequest {
  action: string;
  /** Set for scoped actions. */
  scope: string;
  /** Inputs, checked against the action's fields. */
  params: Record<string, JSONValue>;
  /** Who pressed it. */
  by: string;
  /** Adds text to the output shown under the run in the dashboard. */
  print(...args: unknown[]): void;
  /** Returns one input, or undefined. */
  param<T = JSONValue>(key: string): T | undefined;
}

/** Runs an action. The returned message is shown in the dashboard; throwing marks the run as failed. */
export type ActionHandler = (req: ActionRequest) => string | void | Promise<string | void>;

/** Unsubscribe removes a listener. */
export type Unsubscribe = () => void;
