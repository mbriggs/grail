// Use the actual Rails bundle. Node supplies the socket, with a browser Origin.
import {readFileSync} from "node:fs"
const [bundle, url] = process.argv.slice(2)
const {adapters, createConsumer} = await import("data:text/javascript;base64," + readFileSync(bundle).toString("base64"))
const events = new EventTarget()
globalThis.addEventListener = events.addEventListener.bind(events)
globalThis.removeEventListener = events.removeEventListener.bind(events)
adapters.WebSocket = class extends WebSocket {
  constructor(url, protocols) {
    super(url, {protocols, headers: {Origin: url.replace(/^ws:/, "http:")}})
  }
}
export const consumer = createConsumer(url)
