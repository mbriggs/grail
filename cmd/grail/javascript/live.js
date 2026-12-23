// Support for TurboStreamFrom. The Turbo client subscribes and applies changes.
import {cable} from "@hotwired/turbo-rails"

const source = "turbo-cable-stream-source"
const refreshing = source + "[data-refresh]"

// Fetch the frame named by refresh: whenever the page connects, since changes
// sent while it wasn't listening are gone.
function refetch(element) {
  const frame = document.getElementById(element.dataset.refresh)
  if (frame?.localName !== "turbo-frame" || frame.contains(element)) {
    console.error(`TurboStreamFrom: refresh: "${element.dataset.refresh}" must name a <turbo-frame> that doesn't contain the stream`)
  } else {
    load(frame, element.dataset.refreshPath || location.href)
  }
}

// Turbo can lose a response when several draw in one frame at once. If one is
// being drawn, fetch after it.
const drawing = new Map()
function load(frame, path) {
  if (!frame.isConnected) return
  if (drawing.has(frame)) {
    drawing.set(frame, () => load(frame, path))
  } else if (frame.src) {
    frame.reload()
  } else {
    frame.src = path
  }
}

// A response may predate changes that arrived while it loaded, from any stream.
// Keep recent changes, and apply those since its request again on top of it.
// If there were too many to keep, or no count, fetch once more instead.
const recent = []
const limit = 200
let received = 0
addEventListener("message", event => {
  if (!(event.target instanceof Element) || !event.target.matches(source)) return
  received++
  recent.push(event.data)
  if (recent.length > limit) recent.shift()
}, true)

// The target is the frame, or a form or link that loads into it. A form can load
// two frames at once, so its first response counts from the earlier request, and
// the other has no count.
const started = new WeakMap()
addEventListener("turbo:before-fetch-request", ({target}) => started.set(target, started.get(target) ?? received))
addEventListener("turbo:before-fetch-response", ({target, detail}) => {
  started.set(detail.fetchResponse, started.get(target))
  started.delete(target)
})

addEventListener("turbo:before-frame-render", ({target}) => {
  for (const frame of drawing.keys()) if (!frame.isConnected) drawing.delete(frame)
  if (!drawing.has(target)) drawing.set(target, null)
})
addEventListener("turbo:frame-render", ({target: frame, detail}) => {
  const next = drawing.get(frame)
  drawing.delete(frame)
  if (document.querySelector(`${source}[data-refresh="${CSS.escape(frame.id)}"]`)) {
    const missed = received - started.get(detail.fetchResponse)
    if (missed > 0 && missed <= limit) recent.slice(-missed).forEach(change => replay(frame, change))
    else if (missed !== 0) setTimeout(load, 1000, frame, location.href)
  }
  next?.()
})

// Skip what lies outside the frame, which nothing replaced. Adding a row that the
// response has would move it, so update it in place. Run each action at once
// and in order, since a later one may remove a row that an earlier one added.
function replay(frame, change) {
  const message = document.createElement("template")
  message.innerHTML = change
  for (const stream of document.importNode(message.content, true).querySelectorAll("turbo-stream[target]")) {
    if (!frame.contains(document.getElementById(stream.getAttribute("target")))) continue
    if (["append", "prepend", "before", "after"].includes(stream.getAttribute("action"))) {
      const rows = stream.querySelector("template").content
      for (const row of [...rows.children]) {
        const shown = row.id && document.getElementById(row.id)
        if (shown && frame.contains(shown)) shown.replaceWith(row)
      }
      if (!rows.children.length) continue
    }
    stream.performAction()
  }
}

// The client sets "connected" when the server confirms the subscription.
new MutationObserver(changes => {
  for (const {target} of changes) {
    if (target.matches(refreshing) && target.hasAttribute("connected")) refetch(target)
  }
}).observe(document.documentElement, {subtree: true, attributeFilter: ["connected"]})
document.querySelectorAll(refreshing + "[connected]").forEach(refetch)

// A page restored from history may show what its reader can no longer see.
addEventListener("pageshow", event => {
  if (event.persisted && document.querySelector(source)) location.reload()
})

cable.getConsumer().then(({connection, subscriptions}) => {
  // The bundled client can reopen a socket that the server closed for good,
  // such as after sign-out. It stops its monitor then, so check that first.
  const reopen = connection.reopen
  connection.reopen = () => { if (connection.monitor.isRunning()) return reopen.call(connection) }

  // It also ignores a refused subscription. Clear "connected" and tell the page,
  // which can listen for "live:rejected" to hide what it shows.
  const reject = subscriptions.reject
  subscriptions.reject = identifier => {
    const rejected = reject.call(subscriptions, identifier)
    for (const element of document.querySelectorAll(source)) {
      if (!rejected.includes(element.subscription)) continue
      element.removeAttribute("connected")
      element.dispatchEvent(new CustomEvent("live:rejected", {bubbles: true}))
    }
    return rejected
  }
})
