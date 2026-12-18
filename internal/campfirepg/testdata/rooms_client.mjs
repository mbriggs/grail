import {readFileSync} from "node:fs"
import assert from "node:assert/strict"
const [bundle, url, origin, first, second] = process.argv.slice(2)
const {adapters, createConsumer} = await import("data:text/javascript;base64," + readFileSync(bundle).toString("base64"))
const events = new EventTarget()
globalThis.addEventListener = events.addEventListener.bind(events)
globalThis.removeEventListener = events.removeEventListener.bind(events)
let sockets = 0
adapters.WebSocket = class extends WebSocket {
  constructor(url, protocols) {
    super(url, {protocols, headers: {Origin: origin, Cookie: process.env.SESSION_COOKIE}})
    sockets++
  }
}

const consumer = createConsumer(url)
const room = token => ({channel:"RoomMessagesChannel", signed_stream_name:token})
const refresh = '<turbo-stream action="refresh"></turbo-stream>'
const ready = Promise.withResolvers()
const rejected = Promise.withResolvers()
const initial = Promise.withResolvers()
const post = Promise.withResolvers()
const disconnected = Promise.withResolvers()
const reloaded = Promise.withResolvers()
const revoked = consumer.subscriptions.create(room(first), {
  received(data) { assert.equal(data, refresh); ready.resolve() },
  rejected: rejected.resolve
})
const kept = consumer.subscriptions.create(room(second), {
  received(data) {
    if (data === refresh) return (sockets === 1 ? initial : reloaded).resolve()
    assert.match(data, /still visible/)
    post.resolve()
  },
  rejected() { throw Error("lost the second room") },
  disconnected({willAttemptReconnect}) {
    assert.equal(willAttemptReconnect, false)
    if (sockets === 1) disconnected.resolve()
    else console.log("disconnected")
  }
})
await Promise.all([ready.promise, initial.promise])
assert.equal(sockets, 1)
console.log("revoke")
await rejected.promise
assert.deepEqual(consumer.subscriptions.findAll(revoked.identifier), [])
console.log("publish")
await post.promise
consumer.disconnect()
await disconnected.promise
consumer.connect()
await reloaded.promise
assert.equal(sockets, 2)
assert.equal(consumer.subscriptions.findAll(kept.identifier)[0], kept)
await new Promise(resolve => consumer.subscriptions.create(room(first), {
  connected() { throw Error("old signature restored revoked membership") },
  rejected: resolve
}))
console.log("logout")
