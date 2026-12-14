// A small chat bot wired to the settings dashboard. Without Discord it reads
// lines from stdin, so it runs anywhere:
//
//   AYAR_URL=http://127.0.0.1:8080 AYAR_KEY=ayk_music-bot_... node examples/bot.ts
//
// Type "!ping" and press Enter; change "Command prefix" in the dashboard and
// the next line uses the new prefix.
import { createInterface } from "node:readline";
import { Client, type Schema } from "@ayar/client";

const schema: Schema = {
  sections: [
    {
      id: "general",
      label: "General",
      fields: [
        { key: "prefix", type: "string", label: "Command prefix", default: "!", max_len: 5, required: true },
        { key: "volume", type: "int", label: "Volume", default: 80, min: 0, max: 150, unit: "%", widget: "slider", scoped: true },
        { key: "welcome", type: "string", label: "Welcome message", default: "Hi {user}!", scoped: true },
        { key: "version", type: "string", label: "Running version", default: "", readonly: true },
      ],
    },
  ],
};

const client = new Client({
  url: process.env.AYAR_URL ?? "http://127.0.0.1:8080",
  key: process.env.AYAR_KEY ?? "",
  schema,
  scope: { label: "Server", plural: "Servers" },
  actions: [
    { id: "reload", label: "Reload commands" },
    { id: "announce", label: "Announce", scoped: true, fields: [{ key: "text", type: "text", required: true }] },
  ],
  dashboard: [
    { title: "Commands", metric: "commands.run", type: "bar", agg: "sum", width: 2 },
    { title: "Memory", metric: "mem.mb", type: "gauge", agg: "last", unit: "MB", max: 512 },
  ],
  cachePath: "ayar-cache.json",
});

client.onChange((keys) => console.log("settings changed:", keys.join(", ")));
client.onScopeChange((scope, keys) => console.log(`server ${scope} now sees new ${keys.join(", ")}`));

client.handle("reload", async (req) => {
  req.print("reloading commands\n");
  return `reloaded by ${req.by}`;
});
client.handle("announce", (req) => {
  const text = req.param<string>("text") ?? "";
  if (!text.trim()) throw new Error("nothing to announce");
  console.log(`[${req.scope}] ${text}`);
  return `announced in ${req.scope}`;
});

client.start();
try {
  await client.ready(10_000);
  await client.set({ version: "1.0.0" });
  await client.reportScopes([
    { id: "guild-1", name: "Test server" },
    { id: "guild-2", name: "Friends" },
  ]);
} catch (err) {
  console.warn("running on cached or default settings:", (err as Error).message);
}

setInterval(() => client.gauge("mem.mb", process.memoryUsage().rss / 1e6), 5000).unref();

// Each line is "<server> <message>", e.g. "guild-1 !ping"; the server part is optional.
const rl = createInterface({ input: process.stdin });
rl.on("line", (line) => {
  const [first, ...rest] = line.trim().split(/\s+/);
  const scope = first?.startsWith("guild-") ? first : "guild-1";
  const msg = first?.startsWith("guild-") ? rest.join(" ") : line.trim();
  const prefix = client.getFor<string>(scope, "prefix");
  if (!msg.startsWith(prefix)) return;
  client.count("commands.run");
  const cmd = msg.slice(prefix.length);
  if (cmd === "ping") console.log("pong");
  else if (cmd === "volume") console.log(`volume is ${client.getFor<number>(scope, "volume")}%`);
  else if (cmd === "hello") console.log(client.getFor<string>(scope, "welcome").replace("{user}", "you"));
});
rl.on("close", () => void client.close());
