// Small bridges to the host runtime, so the package has no dependencies and
// still loads where node:fs or node:os don't exist.

/** The parts of node:fs the cache uses. */
export interface FsLike {
  readFileSync(path: string, enc: "utf8"): string;
  writeFileSync(path: string, data: string, opts: { mode: number; flag?: string }): void;
  renameSync(from: string, to: string): void;
  unlinkSync(path: string): void;
  chmodSync(path: string, mode: number): void;
}

interface OsLike {
  hostname(): string;
}

interface ProcessLike {
  pid?: number;
  getBuiltinModule?: (id: string) => unknown;
}

function proc(): ProcessLike | undefined {
  return (globalThis as { process?: ProcessLike }).process;
}

function builtin<T>(id: string): T | undefined {
  try {
    const p = proc();
    if (typeof p?.getBuiltinModule === "function") {
      return p.getBuiltinModule(id) as T | undefined;
    }
  } catch {
    // not available
  }
  return undefined;
}

let fsCache: FsLike | null | undefined;

/** Returns node:fs synchronously when the runtime offers it. */
export function fsSync(): FsLike | undefined {
  if (fsCache === undefined) fsCache = builtin<FsLike>("node:fs") ?? null;
  return fsCache ?? undefined;
}

/** Returns node:fs, importing it when getBuiltinModule is missing (older Deno/Bun). */
export async function fsAsync(): Promise<FsLike | undefined> {
  const fs = fsSync();
  if (fs) return fs;
  try {
    const spec = "node:fs";
    const mod = (await import(spec)) as FsLike & { default?: FsLike };
    fsCache = mod.default ?? mod;
    return fsCache;
  } catch {
    return undefined;
  }
}

/** hostname-pid, or a random name where neither is known. */
export function defaultInstance(): string {
  const os = builtin<OsLike>("node:os");
  const pid = proc()?.pid;
  let host = "";
  try {
    host = os?.hostname() ?? "";
  } catch {
    // ignore
  }
  if (host && pid !== undefined) return `${host}-${pid}`;
  if (host) return host;
  return "ts-" + Math.random().toString(36).slice(2, 10);
}

/** Unrefs a timer under Node/Bun so it alone doesn't keep the process alive. */
export function unref(t: unknown): void {
  const u = (t as { unref?: () => void } | undefined)?.unref;
  if (typeof u === "function") u.call(t);
}
