/**
 * TypeScript client for the ayar settings dashboard (protocol ayar.v1).
 *
 *   const client = new Client({ url: "https://settings.example.com", key: process.env.AYAR_KEY!, schema })
 *   client.start()
 *   await client.ready(10_000)
 *   const volume = client.get<number>("volume")
 *   client.onChange((keys) => console.log("changed", keys))
 */
export { Client, OfflineError, SetError, TimeoutError, SUBPROTOCOL, VERSION, wsURL } from "./client.js";
export type * from "./types.js";
