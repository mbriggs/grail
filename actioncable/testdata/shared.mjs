import assert from "node:assert/strict"
import {once} from "node:events"
import {consumer} from "./consumer.mjs"

// Record frames below the Rails consumer so replay includes duplicate
// subscribe commands and observes exactly when the last listener leaves.
consumer.connect()
const socket = consumer.connection.webSocket
const send = socket.send.bind(socket)
const commands = [], frames = []
socket.send = data => {
  commands.push(JSON.parse(data))
  return send(data)
}
socket.addEventListener("message", ({data}) => {
  const frame = JSON.parse(data)
  if (!["welcome", "ping"].includes(frame.type)) frames.push(frame)
})

const id = {channel: "SharedChannel"}
const events = []
function listen(name, params = id) {
  const status = Promise.withResolvers()
  const sub = consumer.subscriptions.create(params, {
    connected() { events.push([name, "connected"]); status.resolve("connected") },
    rejected() { events.push([name, "rejected"]); status.resolve("rejected") },
    received(message) { events.push([name, message]); this.reply?.(message) }
  })
  return {sub, status: status.promise}
}
async function echo({sub}, value) {
  const reply = Promise.withResolvers()
  sub.reply = reply.resolve
  assert.equal(sub.perform("echo", {value}), true)
  assert.equal(await reply.promise, value)
}

const a = listen("a"), b = listen("b")
assert.deepEqual(await Promise.all([a.status, b.status]), ["connected", "connected"])
await echo(a, "both")
a.sub.unsubscribe()
await echo(b, "second")
assert.equal(commands.filter(c => c.command === "unsubscribe").length, 0)

// A listener added after confirmation shares broadcasts but receives
// no retroactive connected callback. Remove it before reusing the id.
const late = listen("late")
await echo(b, "joined")
late.sub.unsubscribe()
b.sub.unsubscribe()
assert.equal(commands.filter(c => c.command === "unsubscribe").length, 1)
const fresh = listen("fresh")
assert.equal(await fresh.status, "connected")
const denied = {...id, denied: true}
const x = listen("x", denied), y = listen("y", denied)
assert.deepEqual(await Promise.all([x.status, y.status]), ["rejected", "rejected"])
await echo(fresh, "again")
fresh.sub.unsubscribe()
assert.deepEqual(events, [
  ["a", "connected"], ["b", "connected"], ["a", "both"], ["b", "both"],
  ["b", "second"], ["b", "joined"], ["late", "joined"], ["fresh", "connected"],
  ["x", "rejected"], ["y", "rejected"], ["fresh", "again"]
])
const closed = once(socket, "close")
consumer.disconnect()
await closed
console.log(JSON.stringify({commands, frames}))
