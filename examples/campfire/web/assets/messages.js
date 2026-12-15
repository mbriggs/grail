const conversation = document.querySelector("#conversation")
const outbox = document.querySelector("#outbox")
const composer = document.querySelector(".compose")
const csrfToken = document.head.querySelector('meta[name="csrf-token"]').content
const room = composer.action.replace(/\/messages$/, "")
const query = new URLSearchParams(location.search)
const latest = !document.querySelector(".anchor") && !["before", "after", "q"].some(key => query.get(key))
const latestNotice = new Map()
let revision = 0
let pending = false
let running = false
let jumpToLatest = false

// The timeline and individual cards can both be replaced by a stream.
// Keep authorization on the card and build its controls on first use.
conversation.addEventListener("toggle", ({target}) => {
  if (!target.matches(".options[open]") || target.querySelector(".message-actions")) return
  const card = target.closest("article")
  const menu = document.querySelector("#message-actions").content.firstElementChild.cloneNode(true)
  const file = card.querySelector("a.attachment")
  const reply = menu.querySelector(".reply")
  if (file) {
    const download = document.createElement("a")
    download.href = file.href
    download.download = ""
    download.textContent = "Download"
    reply.replaceWith(download)
  } else if (!conversation.classList.contains("can-reply")) {
    reply.remove()
  }
  const edit = target.parentElement.querySelector("a[href$='/edit']")
  if (edit) menu.append(edit)
  const copy = menu.querySelector(".copy")
  const url = card.querySelector(".permalink").href
  copy.onclick = async () => {
    try {
      await navigator.clipboard.writeText(url)
      copy.textContent = "Copied"
      setTimeout(() => { copy.textContent = "Copy link" }, 2000)
    } catch {
      window.prompt("Copy message link", url)
    }
  }
  target.append(menu)
}, true)
conversation.addEventListener("keydown", event => {
  if (event.key !== "Escape") return
  const options = event.target.closest(".options[open]")
  if (!options) return
  options.open = false
  options.querySelector("summary").focus()
})
conversation.classList.add("has-actions")

function atTail(timeline) {
  return latest && !timeline.querySelector(".anchor") &&
    timeline.scrollHeight - timeline.scrollTop - timeline.clientHeight <= 60
}

// A reconnect can span more than the entire visible page. Ask the server
// for the window around the reader instead of applying a stale pixel offset
// to an unrelated set of messages.
function readingPosition(timeline, skip) {
  if (!latest || jumpToLatest || atTail(timeline)) return
  const {top, bottom} = timeline.getBoundingClientRect()
  const card = Array.from(timeline.querySelectorAll(":scope > article"))
    .find(node => {
      const bounds = node.getBoundingClientRect()
      return node.id !== skip && bounds.bottom > top && bounds.top < bottom
    })
  if (card) return {id: card.id, offset: card.getBoundingClientRect().top - top}
}

async function read() {
  const timeline = document.querySelector("#timeline")
  if (document.hidden || timeline.dataset.unread !== "true" || !atTail(timeline)) return
  const body = new URLSearchParams({last_id: timeline.dataset.last})
  const response = await fetch(room + "/read", {
    method: "POST", mode: "same-origin", headers: {"X-CSRF-Token": csrfToken}, body
  })
  if (response.status === 204 && document.querySelector("#timeline") === timeline && timeline.dataset.last === body.get("last_id")) {
    timeline.dataset.unread = "false"
    document.querySelector('[aria-current] .unread')?.remove()
  }
}

// Client IDs correlate local submissions only. They are neither unique
// across authors nor selectors for persisted messages.
function reconcile(card) {
  if (card.dataset.creator !== document.querySelector("#typing").dataset.user) return
  for (const pending of outbox.children) {
    if (pending.dataset.clientMessageId === card.dataset.clientMessageId) {
      pending.remove()
      return true
    }
  }
}

// Keep only unsent forms whose message is still visible. Moving the
// actual form preserves its selection and any submission in flight.
function keepBoostForms(root, replace) {
  const drafts = Array.from(root.querySelectorAll(".boost-form"), form => ({
    form, id: form.closest("article").id, focus: form.contains(document.activeElement)
  }))
  replace()
  for (const {form, id, focus} of drafts) {
    if (form.isConnected) continue
    conversation.querySelector("#" + id)?.append(form)
    if (focus) form.querySelector("input").focus({preventScroll: true})
  }
}

// Compare the original markup, before audio controls, menus and boost
// forms change the DOM. A message timestamp alone misses changes to its
// author, boosts and the viewer's edit privileges.
const rendered = new WeakMap()
function remember(card) {
  rendered.set(card, card.innerHTML)
}
conversation.querySelectorAll("#timeline > article").forEach(remember)

function refreshTimeline(timeline, doc) {
  conversation.querySelector(".room-title").replaceWith(doc.querySelector(".room-title"))
  conversation.dataset.admin = doc.querySelector("#conversation").dataset.admin
  const next = doc.querySelector("#timeline")
  timeline.dataset.last = next.dataset.last
  timeline.dataset.unread = next.dataset.unread
  // Both windows are in creation order. Leave unchanged cards connected
  // so a refresh can't interrupt playback, focus or an open picture.
  let cursor = timeline.firstChild
  function discardUntil(stop) {
    while (cursor !== stop) {
      const removed = cursor
      cursor = cursor.nextSibling
      removed.remove()
    }
  }
  for (const node of Array.from(next.children)) {
    if (node.matches("article")) {
      remember(node)
      const old = document.getElementById(node.id)
      if (old && old.dataset.creator === node.dataset.creator &&
          old.dataset.clientMessageId === node.dataset.clientMessageId &&
          old.dataset.created === node.dataset.created && rendered.get(old) === rendered.get(node)) {
        discardUntil(old)
        // The reading position belongs to the window, not the message.
        old.classList.toggle("anchor", node.classList.contains("anchor"))
        cursor = old.nextSibling
        continue
      }
    }
    timeline.insertBefore(node, cursor)
  }
  discardUntil(null)
}

async function refresh() {
  pending = true
  if (running || document.hidden) return
  running = true
  try {
    let missing
    while (pending) {
      pending = false
      const started = revision
      const timeline = document.querySelector("#timeline")
      const anchor = readingPosition(timeline, missing)?.id
      const response = await fetch(anchor ? room + "/@" + anchor.slice(8) : location.href)
      if (response.redirected || response.status === 404) return location.replace("/")
      if (!response.ok) throw Error("Refresh failed")
      const doc = new DOMParser().parseFromString(await response.text(), "text/html")
      // The reader may have scrolled or chosen Latest during the request.
      const position = readingPosition(timeline, missing)
      if (position?.id !== anchor) {
        pending = true
        continue
      }
      // A deleted anchor returns the tail. Try one visible neighbor before
      // accepting that fallback, even if the entire old page disappeared.
      if (anchor && !missing && !doc.getElementById(anchor) && readingPosition(timeline, anchor)) {
        missing = anchor
        pending = true
        continue
      }
      missing = undefined
      const offset = timeline.scrollTop
      document.querySelector("nav").replaceWith(doc.querySelector("nav"))
      // A sidebar response can race a newer read in a second tab.
      for (const [id, notice] of latestNotice) {
        if (notice.revision > started) renderBadge(id, notice.unread)
      }
      const notified = announcement.firstChild?.pathname
      if (notified && !document.querySelector(`nav a[href="${notified}"] .unread`)) announcement.replaceChildren()
      keepBoostForms(conversation, () => refreshTimeline(timeline, doc))
      if (outbox.childElementCount) timeline.querySelectorAll(":scope > article").forEach(reconcile)
      const card = position && timeline.querySelector("#" + position.id)
      if (card) {
        timeline.scrollTop += card.getBoundingClientRect().top - timeline.getBoundingClientRect().top - position.offset
      } else {
        timeline.scrollTop = latest ? timeline.scrollHeight : offset
      }
      jumpToLatest = false
      await read()
    }
  } catch {
    setTimeout(refresh, 3000)
  } finally {
    running = false
  }
}

// The signed channel sends token-free, server-rendered message cards.
// Only the current tail has a stable insertion point. Search and historical
// windows need a fresh query, as does a change racing an in-flight snapshot.
function patchTimeline(html) {
  const deferPatch = !latest || running || document.hidden || conversation.querySelector(".anchor")
  if (deferPatch && !outbox.childElementCount) return false
  const container = document.createElement("template")
  container.innerHTML = html
  const stream = container.content.firstElementChild
  if (stream?.localName !== "turbo-stream") return false
  const action = stream.getAttribute("action")
  const target = stream.getAttribute("target")
  if (!["append", "replace", "remove"].includes(action)) return false

  let confirmed = false
  const card = stream.querySelector("template")?.content.firstElementChild
  if (action !== "remove") {
    if (card?.localName !== "article" || !/^message-[0-9]+$/.test(card.id)) return false
    if (action === "append" ? target !== "timeline" : card.id !== target) return false
    if (outbox.childElementCount) confirmed = reconcile(card)
  }
  if (deferPatch) {
    if (confirmed) jumpToLatest = true
    return false
  }

  const timeline = document.querySelector("#timeline")
  const following = confirmed || timeline.scrollHeight - timeline.scrollTop - timeline.clientHeight <= 60
  const articles = Array.from(timeline.querySelectorAll(":scope > article"))
  const top = timeline.getBoundingClientRect().top
  const anchor = following ? null : articles.find(node => node.id !== target && node.getBoundingClientRect().bottom > top)
  const offset = anchor?.getBoundingClientRect().top
  const previous = articles.find(node => node.id === target)
  const viewer = document.querySelector("#typing").dataset.user

  if (action === "remove") {
    if (!previous) return true
    if (timeline.querySelector(".older") && previous === articles[0]) return false
    previous.remove()
    if (articles.length === 1) {
      const empty = document.createElement("p")
      empty.className = "empty"
      empty.textContent = "There are no messages yet."
      timeline.append(empty)
    }
  } else {
    const id = card.id.slice(8)
    const mine = card.dataset.creator === viewer
    if (mine || conversation.dataset.admin === "true") {
      const edit = document.createElement("a")
      edit.href = room + "/messages/" + id + "/edit"
      edit.textContent = "Edit"
      card.firstElementChild.append(edit)
    }
    remember(card)
    if (action === "replace") {
      if (previous) keepBoostForms(previous, () => previous.replaceWith(card))
    } else {
      if (articles.some(node => node.id === card.id)) return true
      // Historical imports and concurrent snapshots can arrive out of order.
      const last = articles.at(-1)
      if (last && (BigInt(card.dataset.created) < BigInt(last.dataset.created) ||
          (card.dataset.created === last.dataset.created && BigInt(id) < BigInt(last.id.slice(8))))) return false
      timeline.querySelector(".empty")?.remove()
      timeline.append(card)
      if (!mine && !following) timeline.dataset.unread = "true"
      const limit = Number(conversation.dataset.pageSize)
      if (articles.length >= limit) {
        const oldest = articles[0]
        oldest.remove()
        const link = timeline.querySelector(".older") ?? document.createElement("a")
        link.className = "older"
        link.textContent = "Earlier messages"
        link.href = room + "?before=" + timeline.querySelector("article").id.slice(8)
        if (!link.isConnected) timeline.prepend(link)
      }
    }
  }
  timeline.dataset.last = timeline.querySelector("article:last-of-type")?.id.slice(8) ?? "0"
  if (following) timeline.scrollTop = timeline.scrollHeight
  else if (anchor?.isConnected) timeline.scrollTop += anchor.getBoundingClientRect().top - offset
  return true
}

// Returning from an automatically anchored window keeps the draft mounted.
function showLatest() {
  jumpToLatest = true
  return refresh()
}

conversation.addEventListener("click", event => {
  if (!latest || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
  if (event.target.closest("#timeline > a")?.href !== room) return
  event.preventDefault()
  showLatest()
})

const timeline = document.querySelector("#timeline")
if (latest) timeline.scrollTop = timeline.scrollHeight
else document.querySelector(".anchor")?.scrollIntoView({block:"center"})
conversation.addEventListener("scrollend", () => read().catch(() => setTimeout(refresh, 3000)), true)
// A hidden tab defers incoming changes. On a brief, quiet tab switch
// only acknowledge what is visible. Long absences may have missed frames.
let hiddenAt = document.hidden ? Date.now() : null
document.addEventListener("visibilitychange", () => {
  if (document.hidden) {
    hiddenAt ??= Date.now()
    return
  }
  const stale = hiddenAt !== null && Date.now() - hiddenAt > 60000
  hiddenAt = null
  if (pending || stale) refresh()
  else read().catch(() => setTimeout(refresh, 3000))
})

// Failed reconnect attempts share one grace period. Either transport can
// restore room updates, even when a proxy permanently blocks WebSockets.
let offlineTimer
function disconnected() {
  if (offlineTimer || composer.inert) return
  offlineTimer = setTimeout(() => {
    composer.inert = true
    document.querySelector("#offline").hidden = false
  }, 5000)
}

// A permanent disconnect also covers sign-out from another tab. Check
// access without navigating a still-authorized page back into a new socket.
async function stopRoom(reason) {
  if (reason === "unauthorized") return location.replace("/session/new")
  document.querySelector("#offline").textContent = "Disconnected. Reload to reconnect."
  disconnected()
  try {
    const response = await fetch(room + "/events", {method: "HEAD", redirect: "manual"})
    if (response.type === "opaqueredirect" || response.status === 404) location.replace("/")
  } catch {
    // Stay disconnected if the server is unreachable.
  }
}

function connected() {
  clearTimeout(offlineTimer)
  offlineTimer = undefined
  composer.inert = composer.hasAttribute("data-unavailable")
  document.querySelector("#offline").hidden = true
}

composer.addEventListener("submit", event => {
  if (composer.inert) event.preventDefault()
}, {capture: true})

function fallback() {
  const events = new EventSource(room + "/events")
  events.onopen = connected
  events.onmessage = event => {
    if (event.data === "revoked") {
      events.close()
      location.replace("/")
    } else refresh()
  }
  events.onerror = () => {
    disconnected()
    if (events.readyState === EventSource.CLOSED) refresh()
  }
  return events
}

// A single live announcement sits outside the replaceable sidebar.
// Use only the room name already visible to this session.
const announcement = document.createElement("div")
announcement.id = "room-alert"
announcement.role = "status"
document.body.append(announcement)

function notice(id, at, unread, alert = false) {
  // Read receipts and message jobs travel on independent streams.
  const previous = latestNotice.get(id)
  if (previous && (at < previous.at || (at === previous.at && unread))) return
  latestNotice.set(id, {at, unread, revision: ++revision})
  renderBadge(id, unread)
  const path = "/rooms/" + id
  if (!unread && announcement.firstChild?.pathname === path) announcement.replaceChildren()
  if (!alert) return
  const link = document.querySelector(`nav a[href="${path}"]`)
  if (!link || link.hasAttribute("aria-current")) return
  const target = document.createElement("a")
  target.href = path
  target.textContent = "New message in " + link.textContent.replace(/^● /, "")
  announcement.replaceChildren(target)
}

function renderBadge(id, unread) {
  const link = document.querySelector(`nav a[href="/rooms/${id}"]`)
  if (!link || link.hasAttribute("aria-current")) return
  const dot = link.querySelector(".unread")
  if (!unread) dot?.remove()
  else if (!dot) {
    const marker = document.createElement("span")
    marker.className = "unread"
    marker.setAttribute("aria-label", "Unread")
    marker.textContent = "●"
    link.prepend(marker, " ")
  }
}

// A browser coming back online can wake a backed-off connection early.
// Only one of the timer, network recovery or leaving the page wins.
function retryRoom(events, delay) {
  function cancel() {
    clearTimeout(timer)
    window.removeEventListener("online", retry)
    window.removeEventListener("pagehide", leave)
  }
  function leave() {
    cancel()
    events.close()
  }
  function retry() {
    cancel()
    connectRoom(events, Math.min(delay * 2, 30000))
  }
  // Spread retries when a server restart disconnects a whole room.
  const timer = setTimeout(retry, Math.min(delay + Math.random() * 1000, 30000))
  window.addEventListener("online", retry)
  window.addEventListener("pagehide", leave)
}

function connectRoom(events, delay = 1000) {
  const listeners = new AbortController()
  const {signal} = listeners
  const status = document.querySelector("#typing")
  const channel = channel => JSON.stringify({channel, room_id: status.dataset.room})
  const updates = conversation.dataset.stream
    ? JSON.stringify({channel: "RoomMessagesChannel", signed_stream_name: conversation.dataset.stream})
    : channel("RoomChannel")
  const reads = JSON.stringify({channel: "ReadRoomsChannel"})
  const unreads = JSON.stringify({channel: "UnreadRoomsChannel"})
  const presence = channel("PresenceChannel")
  const typing = channel("TypingNotificationsChannel")
  const socket = new WebSocket("/cable", "actioncable-v1-json")
  const confirmed = new Set()
  const typists = new Map()
  let lastFrame = Date.now()
  let lastStart = 0
  let following = false
  let leaving = false
  let visibilityTimer

  function send(command, identifier, action) {
    if (socket.readyState !== WebSocket.OPEN) return
    const data = action && JSON.stringify({action})
    socket.send(JSON.stringify({command, identifier, data}))
  }

  function follow() {
    // Frames and scroll events can arrive during a brief tab switch.
    // Only scrolling away from the live tail should end presence early.
    if (visibilityTimer && (document.hidden || !following)) return
    const visible = !document.hidden && atTail(document.querySelector("#timeline"))
    if (visible === following || !confirmed.has(updates)) return
    following = visible
    send(visible ? "subscribe" : "unsubscribe", presence)
    if (!visible) confirmed.delete(presence)
  }

  function renderTyping() {
    const names = []
    for (const [id, {name, until}] of typists) {
      if (until <= Date.now()) typists.delete(id)
      else names.push(name)
    }
    const text = names.length ? names.sort().join(", ") + (names.length === 1 ? " is typing…" : " are typing…") : ""
    if (text !== status.textContent) status.textContent = text
  }

  socket.onmessage = event => {
    lastFrame = Date.now()
    const {type, identifier, message, reconnect, reason} = JSON.parse(event.data)
    if (type === "welcome") {
      // The room's first frame refreshes the sidebar. Establish both
      // notice cursors first so no change can fall after that snapshot
      // but before we start listening.
      send("subscribe", reads)
      send("subscribe", unreads)
      send("subscribe", updates)
      send("subscribe", typing)
    } else if (type === "confirm_subscription") {
      confirmed.add(identifier)
      if (identifier === updates) {
        events?.close()
        connected()
        events = null
        delay = 1000
        follow()
      }
    } else if (type === "disconnect") {
      if (!reconnect) {
        leaving = true
        events?.close()
        stopRoom(reason)
      }
      socket.close()
    } else if (type === "reject_subscription") {
      leaving = true
      events?.close()
      location.replace("/")
    } else if (identifier === reads && message) {
      notice(message.room_id, message.at, false)
    } else if (identifier === unreads && message) {
      notice(message.roomId, message.at, true, message.alert)
    } else if (identifier === updates && message) {
      if (patchTimeline(message)) follow()
      else refresh().then(follow)
    } else if (identifier === typing && message?.user && String(message.user.id) !== status.dataset.user) {
      if (message.action === "start") typists.set(message.user.id, {name: message.user.name, until: Date.now() + 5000})
      else typists.delete(message.user.id)
      renderTyping()
    }
  }

  const form = document.querySelector(".compose")
  function stop() {
    if (lastStart && confirmed.has(typing)) send("message", typing, "stop")
    lastStart = 0
  }
  form.addEventListener("input", event => {
    if (!confirmed.has(typing) || !event.target.matches("textarea, .editable")) return
    if (!(event.target.value ?? event.target.textContent).trim()) return stop()
    if (Date.now() - lastStart < 1000) return
    send("message", typing, "start")
    lastStart = Date.now()
  }, {signal})
  form.addEventListener("submit", stop, {signal})
  form.addEventListener("focusout", stop, {signal})
  conversation.addEventListener("scrollend", follow, {capture: true, signal})
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) stop()
    clearTimeout(visibilityTimer)
    visibilityTimer = setTimeout(() => {
      visibilityTimer = undefined
      follow()
    }, 5000)
  }, {signal})
  const renew = setInterval(() => {
    if (following && confirmed.has(presence)) send("message", presence, "refresh")
  }, 50000)
  const heartbeat = setInterval(() => {
    renderTyping()
    if (Date.now() - lastFrame > 15000) socket.close()
  }, 1000)
  window.addEventListener("pagehide", () => {
    leaving = true
    events?.close()
    socket.close()
  }, {signal})
  socket.onclose = () => {
    clearInterval(renew)
    clearInterval(heartbeat)
    clearTimeout(visibilityTimer)
    confirmed.clear()
    typists.clear()
    renderTyping()
    listeners.abort()
    if (!leaving) {
      events ??= fallback()
      if (events.readyState !== EventSource.OPEN) disconnected()
      retryRoom(events, delay)
    }
  }
}

window.addEventListener("pageshow", event => { if (event.persisted) location.reload() })
if (conversation.dataset.live !== "true") read()
else {
  disconnected()
  if ("WebSocket" in window) connectRoom()
  else fallback()
}
