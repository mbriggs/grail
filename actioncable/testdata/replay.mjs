import assert from "node:assert/strict"
import {consumer} from "./consumer.mjs"

const slow = {channel: "Replay", topic: "slow", after: 0}
const live = {channel: "Replay", topic: "live", after: 0}
const fail = () => { throw Error("unexpected disconnect or rejection") }
const subscribed = Promise.withResolvers()
const delivered = Promise.withResolvers()
const closed = Promise.withResolvers()
const resumed = Promise.withResolvers()
let reconnecting = false
const sibling = consumer.subscriptions.create(live, {
  connected() {
    if (reconnecting) this.perform("next")
    else subscribed.resolve()
  },
  disconnected({willAttemptReconnect}) {
    assert.equal(reconnecting, true)
    assert.equal(willAttemptReconnect, false)
    closed.resolve()
  },
  rejected: fail,
  received(data) { (reconnecting ? resumed : delivered).resolve(data) }
})
await subscribed.promise
let count = 0
await new Promise(resolve => consumer.subscriptions.create(slow, {
  connected() { this.perform("next") },
  received(data) {
    assert.equal(++count, 1)
    assert.deepEqual(data, ["slow", 1, "first"])
    this.perform("next")
  },
  rejected: resolve, disconnected: fail
}))
assert.equal(count, 1)
sibling.perform("next")
assert.deepEqual(await delivered.promise, ["live", 1, "after trim"])

// Rails reloads surviving identifiers on welcome. Only the sibling
// should replay. Explicitly retrying the stale cursor still hits the gap.
assert.deepEqual(consumer.subscriptions.subscriptions, [sibling])
reconnecting = true
consumer.disconnect()
await closed.promise
consumer.connect()
assert.deepEqual(await resumed.promise, ["live", 1, "after trim"])
await new Promise(resolve => consumer.subscriptions.create(slow, {
  connected() { this.perform("next") },
  received: fail, rejected: resolve, disconnected: fail
}))
assert.deepEqual(consumer.subscriptions.subscriptions, [sibling])
const recovered = await new Promise(resolve => consumer.subscriptions.create({...slow, after: 2}, {
  connected() { this.perform("next") },
  received: resolve, rejected: fail, disconnected: fail
}))
assert.deepEqual(recovered, ["slow", 3, "after trim"])
for (const sub of [...consumer.subscriptions.subscriptions]) sub.unsubscribe()
consumer.disconnect()
