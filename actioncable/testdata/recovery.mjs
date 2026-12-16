import assert from "node:assert/strict"
import {consumer} from "./consumer.mjs"

const complete = Promise.withResolvers()
const confirmed = []
const received = []
const applied = []
consumer.subscriptions.create("Room", {
  connected({reconnected}) { confirmed.push(reconnected) },
  received([position, text]) {
    received.push(position)
    if (position <= applied.length) return
    assert.equal(position, applied.length + 1)
    applied.push(text)
    if (position === 3) complete.resolve()
  },
  disconnected({willAttemptReconnect}) {
    assert.equal(willAttemptReconnect, true)
    assert.deepEqual(received, [1])
    // Advance the stale and recent-disconnect boundaries without waiting
    // for a jittered poll. Rails decides whether to reopen and resubscribe.
    const monitor = consumer.connection.monitor
    monitor.pingedAt = monitor.disconnectedAt = Date.now() - 60000
    monitor.reconnectIfStale()
  }
})
await complete.promise
assert.deepEqual(confirmed, [false, true])
assert.deepEqual(received, [1, 1, 2, 3])
assert.deepEqual(applied, ["first", "second", "third"])
for (const sub of [...consumer.subscriptions.subscriptions]) sub.unsubscribe()
consumer.disconnect()
