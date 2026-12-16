import assert from "node:assert/strict"
import {consumer} from "./consumer.mjs"
const timer = setTimeout(() => { throw Error("no reply from Grail") }, 5000)
const denied = new Promise(resolve => consumer.subscriptions.create("Private", {
  rejected: resolve,
  connected() { throw Error("unexpected subscription") }
}))
const items = [["first", "second"], {cursor: 2}]
const replies = []
const received = new Promise(resolve => consumer.subscriptions.create({channel:"Echo", room_id:7}, {
  connected({reconnected}) {
    assert.equal(reconnected, false)
    this.perform("history", {items})
    this.perform("say", {text:"café"})
  },
  received(data) {
    replies.push(data)
    if (replies.length <= items.length) return
    assert.deepEqual(replies.slice(0, -1), items)
    assert.deepEqual(data, {action:"say", text:"café"})
    this.unsubscribe()
    resolve()
  }
}))
await Promise.all([received, denied])
const disconnected = await new Promise(resolve => consumer.subscriptions.create("Crash", {
  connected() { this.perform("fail") },
  disconnected: resolve
}))
assert.equal(disconnected.willAttemptReconnect, false)
consumer.disconnect()
clearTimeout(timer)
