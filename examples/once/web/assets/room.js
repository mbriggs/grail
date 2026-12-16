import {Turbo, cable} from "./turbo.min.js"

// Keep normal navigation outside message frames.
Turbo.session.drive = false

const timeline = document.querySelector("[data-stream]")
const consumer = await cable.getConsumer()
const parser = new DOMParser()
let generation = 0
let pending = []
const earlier = document.getElementById("earlier")
const later = document.getElementById("later")
const latest = document.getElementById("latest")
const pageSize = 40
const windowSize = 300
const editing = ".message__body-content--editing"

function trim(edge) {
  while (timeline.childElementCount > windowSize) {
    // Stop at an open editor. The opposite edge remains pageable.
    const dropLast = edge === "before"
      ? !timeline.lastElementChild.querySelector(editing)
      : timeline.firstElementChild.querySelector(editing)
    if (dropLast) {
      timeline.lastElementChild.remove()
      later.hidden = latest.hidden = false
    } else {
      timeline.firstElementChild.remove()
      earlier.hidden = false
    }
  }
}

function apply(stream) {
  const target = document.getElementById(stream.getAttribute("target"))
  if (!target || !timeline.contains(target)) return
  const node = stream.querySelector("template")?.content.firstElementChild
  switch (stream.getAttribute("action")) {
    case "append":
      if (target !== timeline || !node || document.getElementById(node.id)) return
      // An older window has a gap. Read arrivals in database order when
      // paging forward, including any edits and deletes made in the meantime.
      if (!later.hidden) return
      const nearEnd = timeline.getBoundingClientRect().bottom <= innerHeight + 100
      timeline.append(node)
      trim("after")
      if (nearEnd) node.scrollIntoView({block:"nearest"})
      else latest.hidden = false
      break
    case "replace":
      if (node?.id === target.id && target !== timeline) target.replaceWith(node)
      break
    case "remove":
      if (target !== timeline) target.remove()
  }
}

async function page(direction, cursor) {
  const url = new URL(timeline.dataset.history, location.href)
  if (cursor) url.searchParams.set(direction, cursor)
  const response = await fetch(url, {cache:"no-cache"})
  if (response.redirected || !response.ok) return null
  if (response.status === 204) return []
  return [...parser.parseFromString(await response.text(), "text/html").body.children]
}

// Reconnect from the newest page until we overlap the old window.
// On a permalink, refresh the selected window instead of jumping to now.
async function historySince(current) {
  const anchor = timeline.dataset.anchor
  if (anchor !== "0") return page("around", anchor)
  const first = timeline.firstElementChild?.id
  const articles = []
  while (articles.length < windowSize && current === generation) {
    const batch = await page("before", articles[0]?.dataset.messageId)
    if (!batch) return null
    articles.unshift(...batch)
    if (batch.length < pageSize || batch.some(article => article.id === first)) break
  }
  return articles.slice(-windowSize)
}

// Keep a live editor attached. Detaching a frame can interrupt a
// submission and moving a focused field loses the selection.
function showHistory(history) {
  const drafts = [...timeline.querySelectorAll(editing)].map(editor => editor.closest("article"))
  const reading = drafts.find(article => article.contains(document.activeElement)) || drafts[0]
  const top = reading?.getBoundingClientRect().top
  if (reading) {
    const keep = new Set(history.map(article => article.id))
    for (const article of [...timeline.children]) {
      if (!drafts.includes(article) || !keep.has(article.id)) article.remove()
    }
    let next = timeline.firstElementChild
    for (const article of history) {
      if (article.id === next?.id) next = next.nextElementSibling
      else timeline.insertBefore(article, next)
    }
  } else {
    timeline.replaceChildren(...history)
  }
  const at = history.findIndex(article => article.dataset.messageId === timeline.dataset.anchor)
  earlier.hidden = (at < 0 ? history.length : at) < pageSize
  later.hidden = latest.hidden = at < 0 || history.length - at <= pageSize
  if (reading?.isConnected) {
    window.scrollBy(0, reading.getBoundingClientRect().top - top)
  } else if (at >= 0) {
    history[at].classList.add("search-highlight")
    history[at].scrollIntoView({block:"center"})
  } else {
    timeline.dataset.anchor = "0"
    timeline.lastElementChild?.scrollIntoView({block:"end"})
  }
}

async function extend(direction) {
  if (pending || !timeline.dataset.connected) return
  const before = direction === "before"
  const edge = before ? timeline.firstElementChild : timeline.lastElementChild
  if (!edge) return location.reload()
  const current = generation
  pending = []
  try {
    const batch = await page(direction, edge.dataset.messageId)
    if (current !== generation) return
    if (!batch) return location.reload()
    const top = edge.getBoundingClientRect().top
    if (before) {
      earlier.hidden = batch.length < pageSize
      timeline.prepend(...batch)
    } else {
      later.hidden = latest.hidden = batch.length < pageSize
      timeline.append(...batch)
    }
    trim(direction)
    window.scrollBy(0, edge.getBoundingClientRect().top - top)
    pending.forEach(apply)
    pending = null
  } catch {
    if (current === generation) consumer.connection.reopen()
  }
}

if (timeline) {
  timeline.addEventListener("turbo:before-fetch-response", event => {
    const editor = event.target.closest(editing)
    const {response} = event.detail.fetchResponse
    if (!editor || response.ok) return
    event.preventDefault()
    editor.querySelector("[role=alert]").textContent = response.status === 422
      ? "Enter a message." : "Could not save. Check your connection and access to this room."
  })
  timeline.addEventListener("keydown", event => {
    if (event.target.tagName !== "TEXTAREA" || event.isComposing) return
    if (event.key === "Escape") {
      event.target.closest("turbo-frame").querySelector("a").click()
    } else if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) {
      event.preventDefault()
      event.target.form.requestSubmit()
    }
  })
  const observer = new IntersectionObserver(entries => {
    for (const entry of entries) {
      if (entry.isIntersecting && !entry.target.hidden) {
        extend(entry.target === earlier ? "before" : "after")
      }
    }
  })
  for (const button of [earlier, later]) {
    observer.observe(button)
    button.onclick = () => extend(button === earlier ? "before" : "after")
  }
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
      let history = await historySince(current)
      if (generation !== current) return
      // A long absence or a scrolled permalink can put a draft outside
      // the refreshed page. Recheck it against the authorized history.
      const draft = timeline.querySelector(editing)?.closest("article")
      if (history && draft && !history.some(article => article.id === draft.id)) {
        history = await page("around", draft.dataset.messageId)
        if (generation !== current) return
        timeline.dataset.anchor = draft.dataset.messageId
      }
      if (!history) return location.reload()
      showHistory(history)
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
