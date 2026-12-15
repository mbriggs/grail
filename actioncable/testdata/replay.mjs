import assert from "node:assert/strict"
import {consumer} from "./consumer.mjs"

const slow = {channel: "Replay", topic: "slow", after: 0}
const live = {channel: "Replay", topic: "live", after: 0}
const fail = () => { throw Error("unexpected disconnect or rejection") }
const subscribed = Promise.withResolvers()
const delivered = Promise.withResolvers()
const sibling = consumer.subscriptions.create(live, {
  connected: subscribed.resolve, disconnected: fail, rejected: fail,
  received: delivered.resolve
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
const recovered = await new Promise(resolve => consumer.subscriptions.create({...slow, after: 2}, {
  connected() { this.perform("next") },
  received: resolve, rejected: fail, disconnected: fail
}))
assert.deepEqual(recovered, ["slow", 3, "after trim"])
for (const sub of [...consumer.subscriptions.subscriptions]) sub.unsubscribe()
consumer.disconnect()
