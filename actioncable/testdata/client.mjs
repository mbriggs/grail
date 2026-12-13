// Use the actual Rails bundle. Node supplies the socket, with a browser Origin.
import {readFileSync} from "node:fs"
import assert from "node:assert/strict"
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
const consumer = createConsumer(url)
const timer = setTimeout(() => { throw Error("no reply from Grail") }, 5000)
const denied = new Promise(resolve => consumer.subscriptions.create("Private", {
  rejected: resolve,
  connected() { throw Error("unexpected subscription") }
}))
const received = new Promise(resolve => consumer.subscriptions.create({channel:"Echo", room_id:7}, {
  connected({reconnected}) {
    assert.equal(reconnected, false)
    this.perform("say", {text:"café"})
  },
  received(data) {
    assert.deepEqual(data, {action:"say", text:"café"})
    this.unsubscribe()
    resolve()
  }
}))
await Promise.all([received, denied])
consumer.disconnect()
clearTimeout(timer)
