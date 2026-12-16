import {createConsumer} from "./actioncable.esm.js"

const timeline = document.querySelector("[data-stream]")
const consumer = createConsumer("/cable")
const parser = new DOMParser()
let generation = 0
let pending = []

function apply(stream) {
  const target = document.getElementById(stream.getAttribute("target"))
  if (!target || !timeline.contains(target)) return
  const node = stream.querySelector("template")?.content.firstElementChild
  switch (stream.getAttribute("action")) {
    case "append":
      if (target === timeline && node && !document.getElementById(node.id)) timeline.append(node)
      if (timeline.childElementCount > windowSize) timeline.firstElementChild.remove()
      break
    case "replace":
      if (node?.id === target.id && target !== timeline) target.replaceWith(node)
      break
    case "remove":
      if (target !== timeline) target.remove()
  }
}

// Work back from the newest page until we overlap the old window.
// Rebuild from server HTML so edits and removals during the gap win.
const windowSize = 300

async function historySince(anchor, current) {
  const url = new URL(timeline.dataset.history, location.href)
  const articles = []
  while (articles.length < windowSize) {
    const response = await fetch(url, {cache: "no-cache"})
    if (generation !== current || response.redirected || !response.ok) return null
    if (response.status === 204) break
    const page = parser.parseFromString(await response.text(), "text/html").body
    const first = page.firstElementChild
    if (!first) return null
    articles.unshift(...page.children)
    if (articles.some(article => article.id === anchor)) break
    url.searchParams.set("before", first.dataset.messageId)
  }
  return articles.slice(-windowSize)
}

if (timeline) consumer.subscriptions.create({
  channel: "RoomMessagesChannel",
  signed_stream_name: timeline.dataset.stream
}, {
  async connected() {
    // Subscribe first, then close the gap between the initial GET and
    // confirmation. Buffer concurrent changes until the snapshot arrives.
    const current = ++generation
    pending = []
    try {
      const history = await historySince(timeline.firstElementChild?.id, current)
      if (generation !== current) return
      if (!history) return location.reload()
      timeline.replaceChildren(...history)
      pending.forEach(apply)
      pending = null
      timeline.dataset.connected = "true"
    } catch {
      if (current === generation) consumer.connection.reopen()
    }
  },
  received(html) {
    const stream = parser.parseFromString(html, "text/html").querySelector("turbo-stream")
    if (!stream) return
    if (pending) pending.push(stream)
    else apply(stream)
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

// Notifications contain no room data. Fetch the current user's authorized
// list after subscribing and after each change, ignoring superseded reads.
const rooms = document.getElementById("rooms")
let revision = 0
async function refreshRooms() {
  const current = ++revision
  let list
  try {
    const response = await fetch("/users/me/sidebar", {cache: "no-cache"})
    if (response.redirected) return location.reload()
    if (!response.ok) throw new Error("Sidebar unavailable")
    list = parser.parseFromString(await response.text(), "text/html").body
  } catch {
    if (current === revision) consumer.connection.reopen()
    return
  }
  if (current !== revision) return
  rooms.replaceChildren(...list.children)
  if (!timeline) return
  const active = rooms.querySelector(`[data-room="${timeline.dataset.room}"] a`)
  if (!active) {
    timeline.replaceChildren()
    location.replace("/")
    return
  }
  document.querySelector("h2").textContent = active.textContent
}
consumer.subscriptions.create("SidebarChannel", {
  connected: refreshRooms,
  received: refreshRooms,
  disconnected() { revision++ }
})
