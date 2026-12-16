import {createConsumer} from "./actioncable.esm.js"

const timeline = document.querySelector("[data-stream]")
const consumer = createConsumer("/cable")
const parser = new DOMParser()
let generation = 0
let pending = []

function append(article) {
  if (article && !document.getElementById(article.id)) timeline.append(article)
}

consumer.subscriptions.create({
  channel: "RoomMessagesChannel",
  signed_stream_name: timeline.dataset.stream
}, {
  async connected() {
    // Subscribe first, then close the gap between the initial GET and
    // confirmation. Buffer concurrent appends until the snapshot arrives.
    const current = ++generation
    pending = []
    try {
      const response = await fetch(location.href, {cache: "no-store"})
      const snapshot = parser.parseFromString(await response.text(), "text/html").getElementById(timeline.id)
      if (generation !== current) return
      if (!response.ok || !snapshot) return location.reload()
      timeline.replaceChildren(...snapshot.children)
      pending.forEach(append)
      pending = null
      timeline.dataset.connected = "true"
    } catch {
      if (current === generation) consumer.connection.reopen()
    }
  },
  received(html) {
    const stream = parser.parseFromString(html, "text/html").querySelector("turbo-stream")
    if (stream?.getAttribute("target") !== timeline.id) return
    const article = stream.querySelector("template").content.firstElementChild
    if (pending) pending.push(article)
    else append(article)
  },
  disconnected() {
    generation++
    delete timeline.dataset.connected
  },
  rejected() {
    generation++
    timeline.replaceChildren()
    delete timeline.dataset.connected
  }
})
addEventListener("pagehide", () => consumer.disconnect())
addEventListener("pageshow", event => { if (event.persisted) location.reload() })
