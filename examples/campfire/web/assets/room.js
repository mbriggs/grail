import "./confirm.js"
import "./edit-keys.js"
import {remember, rememberPart, editing, draftSelector, mergeHistory} from "./message_snapshots.js"
import {group} from "./message.js"
import {consumer} from "./connection.js"
import {announcer} from "./announcements.js"

const parser = new DOMParser()

// Turbo replaces the body but keeps the document and its Cable connection.
// Release the old room while its editor is still attached.
let visit
document.addEventListener("turbo:before-render", () => visit?.abort())
// Unsubscribe before the shared client closes the socket.
addEventListener("pagehide", () => visit?.abort(), {capture:true})
document.addEventListener("turbo:render", connect)
connect()

function connect() {
  const rooms = document.getElementById("rooms")
  if (!rooms) return
  visit = new AbortController()
  const {signal} = visit
  function subscribe(identifier, callbacks) {
    const subscription = consumer.subscriptions.create(identifier, callbacks)
    signal.addEventListener("abort", () => {
      subscription.unsubscribe()
      callbacks.disconnected?.()
    })
    return subscription
  }

  const timeline = document.querySelector("[data-stream]")
  const refreshRooms = sidebar(rooms, timeline, subscribe, signal)
  if (!timeline) return
  messages(timeline, subscribe, signal, refreshRooms)
  typing(timeline, subscribe, signal)
  presenceUpdates(timeline, subscribe, signal)
}

function messages(timeline, subscribe, signal, refreshRooms) {
  let generation = 0
  let pending = []
  const earlier = document.getElementById("earlier")
  const later = document.getElementById("later")
  const latest = document.getElementById("latest")
  const pageSize = Number(timeline.dataset.pageSize)
  const windowSize = 300
  const frameUpdates = new WeakMap()
  const announce = announcer(document.getElementById("announcements"), signal)

  // The message that someone is working in by keyboard. Saving, reacting and deleting remove
  // the control that had the focus, and so can a change that arrives from elsewhere.
  let working
  document.addEventListener("focusin", event => {
    const article = event.target.closest("article")
    working = article?.parentElement === timeline ? article : null
  }, {signal})
  document.addEventListener("pointerdown", () => { working = null }, {signal})

  // Put a focus that was lost on the first of these messages that is still there.
  function refocus(...articles) {
    if (!working || document.activeElement !== document.body) return
    if (working.isConnected && working.querySelector(draftSelector)) return
    const next = articles.find(article => article?.isConnected)
    const target = next?.querySelector(".message__options-btn") ?? document.getElementById("composer")
    target?.focus({preventScroll:true})
  }

  // Cable delivers boosts in commit order. Skip the redirect and list
  // read while subscribed. Other pages and offline rooms use the HTML.
  timeline.addEventListener("turbo:before-fetch-request", ({target, detail}) => {
    const frame = target.closest("turbo-frame.message__body")
    if (frame) frameUpdates.set(frame, {})
    if (timeline.dataset.connected && target.matches(".quick-boosts, .boost-delete, .boost-form")) {
      detail.fetchOptions.headers.Prefer = "return=minimal"
    }
  }, {signal})
  timeline.addEventListener("turbo:submit-end", ({target, detail}) => {
    if (!detail.success || !target.matches(".boost-form")) return
    const input = target.querySelector("input[role=combobox]")
    if (input.value === detail.formSubmission.body.get(input.name)) target.remove()
    refocus(working)
  }, {signal})
  // A redirect started offline can arrive after the room catches up.
  timeline.addEventListener("turbo:before-frame-render", event => {
    // Compare server markup before the browser sets up links and players.
    const update = frameUpdates.get(event.target)
    if (update) update.response = event.detail.newFrame.querySelector("message-content")?.outerHTML
    if (timeline.dataset.connected && event.target.hasAttribute("data-boosts")) {
      event.detail.render = () => {}
      return
    }
    const render = event.detail.render
    event.detail.render = (frame, next) => {
      render(frame, next)
      refocus(working)
    }
  }, {signal})

  // Turbo can remove a post before Cable delivers the deletion.
  const removals = new MutationObserver(changes => {
    for (const change of changes) {
      if (!change.removedNodes.length) continue
      const next = change.nextSibling
      const following = next?.nodeType === Node.ELEMENT_NODE ? next : next?.nextElementSibling
      group(following)
      const previous = change.previousSibling
      if ([...change.removedNodes].includes(working)) {
        refocus(document.getElementById(working.id), following, previous?.nodeType === Node.ELEMENT_NODE ? previous : previous?.previousElementSibling)
      }
    }
  })
  removals.observe(timeline, {childList:true})
  signal.addEventListener("abort", () => removals.disconnect(), {once:true})

  function trim(edge) {
    while (timeline.childElementCount > windowSize) {
      // Stop at an open editor. The opposite edge remains pageable.
      const dropLast = edge === "before"
        ? !timeline.lastElementChild.querySelector(draftSelector)
        : timeline.firstElementChild.querySelector(draftSelector)
      if (dropLast) {
        timeline.lastElementChild.remove()
        later.hidden = latest.hidden = false
      } else {
        timeline.firstElementChild.remove()
        group(timeline.firstElementChild)
        earlier.hidden = false
      }
    }
  }

  // Keep the content below a live change in place. Measure the remaining
  // shift after layout so native scroll anchoring never compensates twice.
  function keepScroll(target, change) {
    if (target.getBoundingClientRect().top >= innerHeight) return change()
    const bottom = timeline.getBoundingClientRect().bottom
    change()
    window.scrollBy(0, timeline.getBoundingClientRect().bottom - bottom)
  }

  function apply(stream) {
    const id = stream.getAttribute("target")
    const target = document.getElementById(id)
    const node = stream.querySelector("template")?.content.firstElementChild
    // The editor replaces the presentation. Remember changes that race
    // its return trip, including while a previous response is reloading.
    if (node?.matches("message-content") && node.id === id) {
      const frame = document.getElementById(id.replace(/^presentation_/, "edit_"))
      const update = frameUpdates.get(frame)
      if (update) update.live = node.outerHTML
    }
    if (!target || !timeline.contains(target)) return
    switch (stream.getAttribute("action")) {
      case "append":
        if (!node || document.getElementById(node.id)) return
        if (target.matches(".boosts") && node.matches(".boost")) return keepScroll(target, () => target.append(node))
        if (target !== timeline) return
        // An older window has a gap. Read arrivals in database order when
        // paging forward, including any edits and deletes made in the meantime.
        const other = node.dataset.creator !== timeline.dataset.viewer
        if (!later.hidden) {
          if (other) announce.elsewhere()
          return
        }
        if (other) announce.arrived(node)
        const nearEnd = timeline.getBoundingClientRect().bottom <= innerHeight + 100
        timeline.append(remember(node))
        node.querySelector("message-sound")?.play()
        trim("after")
        if (nearEnd) node.scrollIntoView({block:"nearest"})
        else latest.hidden = false
        break
      case "replace":
        if (node?.id === target.id && target !== timeline) keepScroll(target, () => {
          rememberPart(node)
          target.replaceWith(node)
          announce.clear()
          refocus(working)
        })
        break
      case "remove":
        if (target === timeline) return
        if (target.matches("article")) keepDraft(target)
        keepScroll(target, () => {
          const next = target.nextElementSibling
          target.remove()
          announce.clear()
          // Regroup before measuring. Revealing the next author's name
          // changes the height before the removal observer runs.
          group(next)
          if (working !== target) refocus(working)
        })
    }
  }

  const missingEdge = new Error("History boundary disappeared")
  const unavailable = new Error("History unavailable")
  let outages = 0
  async function page(direction, cursor) {
    const url = new URL(timeline.dataset.history, location.href)
    if (cursor) url.searchParams.set(direction, cursor)
    const response = await fetch(url, {signal, cache:"no-cache"})
    // A post can disappear between pages. Read the authorized window
    // again without that cursor before treating the room as gone.
    if (response.status === 404 && !response.redirected && cursor && direction !== "around") throw missingEdge
    // A restart or an overloaded server says nothing about the room. Reloading
    // would drop picked files, so read it again later instead.
    if (serverBusy(response)) throw unavailable
    if (response.redirected || !response.ok) return null
    if (response.status === 204) return []
    return [...parser.parseFromString(await response.text(), "text/html").body.children].map(remember)
  }

  // The socket can work while history doesn't, so reconnecting would try again without
  // end. Wait up to half a minute, and not in step with every other reader.
  function readLater() {
    const current = generation
    setTimeout(() => {
      if (!signal.aborted && current === generation) synchronize()
    }, outageWait(outages++))
  }

  // Reconnect from the newest page until we overlap the old window.
  // On a permalink, refresh the selected window instead of jumping to now.
  async function historySince(current, readers) {
    const anchor = readers.map(post => post.dataset.messageId).join(",") || timeline.dataset.anchor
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

  function editors() {
    return [...timeline.children].filter(article => article.querySelector(draftSelector))
  }

  // Refresh a contiguous window covering the drafts, even when a long
  // absence has pushed them off the newest page. Deleted posts stay gone.
  async function refreshEditors(current, history) {
    const drafts = editors()
    if (drafts.every(draft => history.some(article => article.id === draft.id))) return history
    for (const draft of drafts) {
      const anchor = draft.dataset.messageId
      const posts = await page("around", anchor)
      if (!posts || generation !== current) return null
      const at = posts.findIndex(article => article.id === draft.id)
      if (at < 0) continue
      const last = drafts.at(-1)
      while (posts.length - at < windowSize && !posts.some(article => article.id === last.id)) {
        const batch = await page("after", posts.at(-1).dataset.messageId)
        if (!batch || generation !== current) return null
        posts.push(...batch)
        if (batch.length < pageSize) break
      }
      timeline.dataset.anchor = anchor
      const start = Math.min(at, Math.max(0, posts.length - windowSize))
      return posts.slice(start, start + windowSize)
    }
    return history
  }

  // Keep a live editor attached. Detaching a frame can interrupt a
  // submission and moving a focused field loses the selection.
  function showHistory(history, reader) {
    const drafts = editors()
    const reading = drafts.find(article => article.contains(document.activeElement)) || drafts[0] || reader
    const top = reading?.getBoundingClientRect().top
    for (const draft of drafts) {
      if (!history.some(article => article.id === draft.id)) keepDraft(draft)
    }
    mergeHistory(timeline, history, drafts)
    history.forEach(group)
    refocus(working)
    const anchor = drafts.length ? timeline.dataset.anchor : reader?.dataset.messageId || timeline.dataset.anchor
    const at = history.findIndex(article => article.dataset.messageId === anchor)
    earlier.hidden = (at < 0 ? history.length : at) < pageSize
    later.hidden = latest.hidden = at < 0 || history.length - at <= pageSize
    if (later.hidden) announce.caughtUp()
    const restored = reading && document.getElementById(reading.id)
    if (restored) {
      window.scrollBy(0, restored.getBoundingClientRect().top - top)
    } else if (at >= 0) {
      history[at].classList.add("search-highlight")
      history[at].scrollIntoView({block:"center"})
    } else {
      timeline.dataset.anchor = "0"
      timeline.lastElementChild?.scrollIntoView({block:"end"})
    }
  }

  async function extend(direction) {
    if (signal.aborted || pending || !timeline.dataset.connected) return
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
        // Paging to the live tail retires the original permalink. On
        // reconnect, catch up from the tail even with a draft open.
        if (later.hidden) {
          timeline.dataset.anchor = "0"
          announce.caughtUp()
        }
        timeline.append(...batch)
      }
      trim(direction)
      window.scrollBy(0, edge.getBoundingClientRect().top - top)
      pending.forEach(apply)
      pending = null
      outages = 0
    } catch (error) {
      if (current !== generation) return
      if (error === missingEdge) return synchronize()
      if (error === unavailable) return readLater()
      consumer.connection.close()
    }
  }

  import("./composer.js").then(({compose}) => {
    if (!signal.aborted) compose(timeline, beginPost, signal)
  }, () => {})
  timeline.addEventListener("turbo:before-fetch-response", event => {
    const {response} = event.detail.fetchResponse
    if (response.ok) return
    const frame = event.target.closest("turbo-frame.message__body")
    if (!frame) return
    const editor = frame.querySelector(editing)
    // A moderator can lose the role while reading or editing another person's post.
    if (response.status === 403 && frame.closest("article").dataset.creator !== timeline.dataset.viewer) {
      timeline.removeAttribute("data-admin")
      if (!editor) {
        event.preventDefault()
        const error = document.createElement("div")
        error.role = "alert"
        frame.append(error)
        error.textContent = "You can no longer edit this message."
        return
      }
    }
    if (!editor) return
    event.preventDefault()
    const operation = event.target.elements?._method?.value === "DELETE" ? "delete" : "save"
    const reason = response.status === 403
      ? "You no longer have permission." : "Check your connection and access to this room."
    editor.querySelector("[role=alert]").textContent = response.status === 422
      ? "Enter a message." : `Could not ${operation}. ${reason}`
  })
  timeline.addEventListener("turbo:fetch-request-error", event => {
    const error = event.target.closest("turbo-frame.message__body")?.querySelector(editing + " [role=alert]")
    if (error) error.textContent = "Could not confirm that this was saved. Check your connection, then try again."
  }, {signal})
  // Once a message is gone, so is its editor. Hand what was typed there to the outbox, which
  // history and reloads leave alone.
  const typed = new WeakSet(), saving = new WeakSet(), deleting = new WeakSet()
  for (const type of ["beforeinput", "input", "paste", "drop"]) {
    timeline.addEventListener(type, ({target}) => {
      if (target.closest(editing)) typed.add(target.closest("article"))
    }, {signal, capture:true})
  }
  for (const type of ["turbo:submit-start", "turbo:submit-end"]) {
    timeline.addEventListener(type, ({target, detail}) => {
      const article = target.closest("article")
      // Boosts have forms of their own in the message.
      if (!target.closest(editing)) return
      if (target.elements._method?.value === "DELETE") {
        if (type === "turbo:submit-start") deleting.add(article)
        else if (!detail.success) deleting.delete(article)
      } else if (type === "turbo:submit-start") saving.add(article)
      else {
        saving.delete(article)
        if (detail.success) typed.delete(article)
      }
    }, {signal})
  }
  signal.addEventListener("abort", () => {
    for (const article of editors()) keepDraft(article, "This edit wasn’t saved.")
  })
  function keepDraft(article, why = "This edit wasn’t saved, because its message is gone.") {
    const field = article.querySelector(editing)?.querySelector("lexxy-editor, textarea")
    if (!field || !typed.has(article) || deleting.has(article)) return
    const text = field.querySelector("[contenteditable=true]")?.innerText ?? field.value
    typed.delete(article)
    const reason = ` (${saving.has(article) ? "This edit may not have been saved." : why})`
    if (!timeline.dispatchEvent(new CustomEvent("orphaned-draft", {cancelable:true, detail:{value:field.value, text, reason}}))) return
    // The plain composer can't take it back, so leave the text there to copy. After a
    // reload the full composer finds it where it keeps its own.
    const id = crypto.randomUUID?.() ?? String(Math.random())
    const store = change => {
      try {
        const key = `outbox-${timeline.dataset.viewer}-${timeline.dataset.room}`
        sessionStorage.setItem(key, JSON.stringify(change(JSON.parse(sessionStorage.getItem(key) ?? "[]"))))
      } catch { /* Storage can be disabled. */ }
    }
    store(kept => [...kept, [id, field.value, text, reason]])
    const item = document.getElementById("pending-message").content.firstElementChild.cloneNode(true)
    item.classList.add("message--failed")
    item.querySelector(".lexxy-content").textContent = text + reason
    const close = [...item.querySelectorAll("button")].at(-1)
    close.hidden = false
    close.onclick = () => {
      item.remove()
      store(kept => kept.filter(entry => entry[0] !== id))
    }
    document.getElementById("outbox").append(item)
  }
  timeline.addEventListener("turbo:frame-load", event => {
    const frame = event.target
    const update = frameUpdates.get(frame)
    frameUpdates.delete(frame)
    const editor = frame.querySelector(editing)
    // HTTP and Cable can arrive in either order. Only a fresh read can
    // settle a disagreement. Never replace an open draft.
    if (!editor && update?.live && update.live !== update.response) frame.reload()
    if (!editor) return
    const behavior = matchMedia("(prefers-reduced-motion: reduce)").matches ? "instant" : "smooth"
    requestAnimationFrame(() => editor.scrollIntoView({block:"center", behavior}))
  })
  const observer = new IntersectionObserver(entries => {
    for (const entry of entries) {
      if (entry.isIntersecting && !entry.target.hidden) {
        extend(entry.target === earlier ? "before" : "after")
      }
    }
  })
  signal.addEventListener("abort", () => observer.disconnect())
  for (const button of [earlier, later]) {
    observer.observe(button)
    button.onclick = () => extend(button === earlier ? "before" : "after")
  }

  function parseStream(html) {
    return parser.parseFromString(html, "text/html").querySelector("turbo-stream")
  }

  function receive(html) {
    if (signal.aborted) return
    const stream = parseStream(html)
    if (!stream) return
    if (pending) pending.push(stream)
    else apply(stream)
  }

  // A confirmed POST is already in history. If a page is outstanding or
  // the reader is behind, supersede that window instead of appending across
  // a gap. Keep following the send if Cable reconnects during the read.
  let subscribed = false
  let followLatest = false

  // Keep the composer, picked files and pending posts alive even when
  // browser storage is unavailable. Modified clicks still open the link.
  latest.addEventListener("click", event => {
    if (event.button || event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return
    event.preventDefault()
    history.replaceState(history.state, "", latest.href)
    jumpToLatest()
  }, {signal})

  function jumpToLatest() {
    followLatest = true
    if (subscribed) synchronize()
  }

  function beginPost(clientID) {
    const started = generation
    return html => sent(html, clientID, started)
  }

  function sent(html, clientID, started) {
    if (signal.aborted) return
    // Only an append for this submission can clear its pending copy.
    const stream = parseStream(html)
    const post = stream?.querySelector("template")?.content.firstElementChild
    if (!post?.dataset.messageId || stream.getAttribute("action") !== "append" ||
        stream.getAttribute("target") !== timeline.id || post.dataset.creator !== timeline.dataset.viewer ||
        post.dataset.clientMessageId !== clientID) throw new Error("Unconfirmed message")
    // A reconnect during the POST may already have observed a deletion.
    // Refresh in that case, even if the new history finished first.
    if (started === generation && later.hidden && !pending) return apply(stream)
    jumpToLatest()
  }

  // Buffer live changes until the authorized snapshot arrives.
  async function synchronize(retry = true) {
    const current = ++generation
    pending = []
    try {
      // Offer one page of candidates in reading order. A moderation
      // pass may have removed several posts while the tab was away.
      const readers = []
      if (!followLatest && current > 1 && timeline.getBoundingClientRect().bottom > innerHeight + 100 && !timeline.querySelector(draftSelector)) {
        let post = [...timeline.children].find(article => article.getBoundingClientRect().bottom > 0)
        while (post && readers.length < pageSize) {
          readers.push(post)
          post = post.nextElementSibling
        }
      }
      let history = followLatest ? await page() : await historySince(current, readers)
      if (generation !== current) return
      if (history) history = await refreshEditors(current, history)
      if (generation !== current) return
      if (!history) return location.reload()
      if (followLatest && !editors().length) timeline.dataset.anchor = "0"
      followLatest = false
      showHistory(history, readers.find(post => history.some(article => article.id === post.id)))
      pending.forEach(apply)
      pending = null
      outages = 0
      timeline.dataset.connected = "true"
    } catch (error) {
      if (current !== generation) return
      if (retry && error === missingEdge) return synchronize(false)
      if (error === unavailable) return readLater()
      consumer.connection.close()
    }
  }

  // Use the message subscription as the room heartbeat. A brief reconnect
  // leaves the composer usable while history catches up.
  const composer = document.getElementById("composer")?.closest("form")
  const offline = document.getElementById("offline")
  let offlineTimer
  let writing // What had the focus in the composer when it stopped taking input.
  signal.addEventListener("abort", () => clearTimeout(offlineTimer))
  function scheduleOffline() {
    clearTimeout(offlineTimer)
    offlineTimer = setTimeout(() => {
      if (composer.contains(document.activeElement)) writing = document.activeElement
      composer.inert = true
      offline.hidden = false
    }, 5000)
  }

  // A suspended tab can miss deliveries without losing its socket.
  // A disconnected room already reloads both snapshots on subscription.
  let hiddenAt
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState !== "visible") {
      hiddenAt = Date.now()
      return
    }
    if (subscribed && hiddenAt != null && Date.now() - hiddenAt > 60_000) {
      synchronize()
      refreshRooms()
    }
    hiddenAt = null
  }, {signal})

  scheduleOffline()
  subscribe({
    channel: "RoomMessagesChannel",
    signed_stream_name: timeline.dataset.stream
  }, {
    connected() {
      subscribed = true
      clearTimeout(offlineTimer)
      composer.inert = false
      // Someone who has moved on since then keeps their place.
      if (document.activeElement === document.body) writing?.focus({preventScroll:true})
      writing = null
      offline.hidden = true
      return synchronize()
    },
    received: receive,
    disconnected() {
      subscribed = false
      if (!signal.aborted) scheduleOffline()
      generation++
      delete timeline.dataset.connected
    },
    rejected() {
      subscribed = false
      scheduleOffline()
      generation++
      timeline.replaceChildren()
      delete timeline.dataset.connected
    }
  })
}

const serverBusy = response => response.status >= 500 || response.status === 429
const outageWait = failures => Math.min(30_000, 1000 * 2 ** failures) * (1 + Math.random()) / 2

// Notifications contain no room data. Fetch the current user's authorized
// list after subscribing and after each change, ignoring superseded reads.
function sidebar(rooms, timeline, subscribe, signal) {
  const menu = document.getElementById("menu-toggle")
  menu.onclick = () => menu.setAttribute("aria-expanded", menu.getAttribute("aria-expanded") !== "true")
  document.addEventListener("keydown", event => {
    if (event.key === "Escape" && menu.getAttribute("aria-expanded") === "true") {
      menu.setAttribute("aria-expanded", "false")
      menu.focus()
    }
  }, {signal})

  let revision = 0
  let running = 0
  let queued = false
  let outages = 0
  let connection = new AbortController()
  async function refreshRooms() {
    // A read in another tab supersedes both in-flight snapshots, even
    // when its refresh has to wait for a slot.
    revision++
    if (running === 2) {
      queued = true
      return
    }
    running++
    try {
      do {
        queued = false
        await renderRooms(revision)
      } while (queued)
    } finally {
      running--
    }
  }

  async function renderRooms(current) {
    let list
    try {
      const response = await fetch(rooms.dataset.sidebar, {signal:connection.signal, cache:"no-cache"})
      if (current !== revision || signal.aborted) return
      if (response.redirected) return location.reload()
      if (serverBusy(response)) {
        // As with the history, a working socket is no reason to ask again at once.
        setTimeout(() => {
          if (!signal.aborted && current === revision) refreshRooms()
        }, outageWait(outages++))
        return
      }
      if (!response.ok) throw new Error("Sidebar unavailable")
      const body = parser.parseFromString(await response.text(), "text/html")
      list = ["ping-list", "shared-rooms", "sidebar-avatar"].map(id => body.getElementById(id))
      if (list.includes(null)) throw new Error("Incomplete sidebar")
      // Apply the browser's locale before mounting the shared rooms.
      const shared = body.getElementById("shared-rooms")
      const byName = (a, b) => a.dataset.name.toLowerCase().localeCompare(b.dataset.name.toLowerCase())
      for (const room of Array.from(shared.children).sort(byName)) shared.append(room)
    } catch {
      if (current === revision) consumer.connection.close()
      return
    }
    if (current !== revision) return
    outages = 0
    // Keep the scroll container and the picker mounted across broadcasts.
    // A room is a link, and someone to ping is a button.
    const place = node => node.getAttribute("href") ?? node.value
    const focused = rooms.contains(document.activeElement) ? place(document.activeElement) : null
    for (const section of list) rooms.closest("aside").querySelector("#" + section.id).replaceWith(section)
    if (focused && document.activeElement === document.body) {
      const same = [...rooms.querySelectorAll("a, button")].find(node => place(node) === focused)
      ;(same ?? document.getElementById("new-ping")).focus({preventScroll:true})
    }
    const unread = rooms.querySelectorAll(".unread").length
    menu.setAttribute("aria-label", unread ? "Room menu, unread messages" : "Room menu")
    updateBadge(unread).catch(error => console.warn("Updating room badge", error))
    if (!timeline) return
    // Invisible memberships keep room access without a sidebar link.
    const active = rooms.querySelector(`[data-room="${timeline.dataset.room}"]`)
    if (!active) {
      timeline.replaceChildren()
      // A sidebar update can beat the response to a send. Keep the author's copy.
      if (document.querySelector("[data-pending-message]")) return
      location.replace("/")
      return
    }
    document.querySelector("#room-settings").href = active.dataset.settings
    document.getElementById("room-name").textContent = active.dataset.name
    document.title = active.dataset.name
  }
  async function updateBadge(unread) {
    if (unread) await navigator.setAppBadge?.(unread)
    else await navigator.clearAppBadge?.()
  }

  async function dismissNotifications({room_id, at}) {
    if (!navigator.serviceWorker || !window.Notification) return
    const registration = await navigator.serviceWorker.getRegistration(location.origin)
    if (!registration?.getNotifications) return
    for (const notification of await registration.getNotifications()) {
      const data = notification.data
      if (data?.room_id === room_id && data.at <= at) notification.close()
    }
  }

  function dismiss(read) {
    dismissNotifications(read).catch(error => console.warn("Closing room notifications", error))
  }
  if (timeline) dismiss({room_id:Number(timeline.dataset.room), at:Number(timeline.dataset.openedAt) / 1e6})

  // Every room page has a sidebar, even without a timeline. Failed reads
  // close the same socket. Only its disconnect schedules an early retry.
  let retryTimer
  subscribe("SidebarChannel", {
    connected() {
      clearTimeout(retryTimer)
      return refreshRooms()
    },
    received(message) {
      if (message === "refresh") return refreshRooms()
      const read = JSON.parse(message)
      if (read.refresh) refreshRooms()
      dismiss(read)
    },
    disconnected({willAttemptReconnect} = {}) {
      clearTimeout(retryTimer)
      if (willAttemptReconnect) retryTimer = setTimeout(() => consumer.connect(), 1000 + Math.random()*1000)
      revision++
      queued = false
      connection.abort()
      connection = new AbortController()
    }
  })
  return refreshRooms
}

// Typing is transient. Stop on send or clearing the editor and expire
// authors independently when a tab closes without sending a stop.
function typing(timeline, subscribe, signal) {
  const indicator = document.getElementById("typing")
  const authors = new Map()
  function remove(id) {
    authors.delete(id)
    render()
  }
  function render() {
    indicator.textContent = [...authors.values()].map(author => author.name).sort().join(", ")
  }
  let last = -Infinity
  signal.addEventListener("abort", stop)
  const channel = subscribe({
    channel:"TypingNotificationsChannel", room_id:Number(timeline.dataset.room)
  }, {
    connected() { indicator.dataset.ready = "" },
    disconnected() {
      delete indicator.dataset.ready
      for (const author of authors.values()) clearTimeout(author.timer)
      authors.clear()
      render()
      last = -Infinity
    },
    received({action,user}) {
      if (String(user.id) === timeline.dataset.viewer) return
      clearTimeout(authors.get(user.id)?.timer)
      if (action === "stop") return remove(user.id)
      authors.set(user.id, {name:user.name, timer:setTimeout(() => remove(user.id), 5000)})
      render()
    }
  })
  const form = indicator.closest("form")
  function stop() {
    if (last !== -Infinity) channel.perform("stop")
    last = -Infinity
  }
  form.addEventListener("lexxy:change", event => {
    if (!indicator.hasAttribute("data-ready")) return
    if (event.target.isBlank) return stop()
    const now = performance.now()
    if (now - last >= 1000 && channel.perform("start")) last = now
  })
  form.addEventListener("submit", stop)
}

// Brief tab switches keep the visit active. Each reconnect creates a new
// server visit, so a hidden page must announce its absence again.
function presenceUpdates(timeline, subscribe, signal) {
  let connected, present, change, heartbeat
  const presence = subscribe({
    channel:"PresenceChannel", room_id:Number(timeline.dataset.room)
  }, {
    connected() {
      connected = present = true
      startHeartbeat()
      visibilityChanged()
    },
    disconnected() {
      connected = false
      clearTimeout(change)
      clearInterval(heartbeat)
    }
  })
  function startHeartbeat() {
    clearInterval(heartbeat)
    heartbeat = setInterval(() => presence.perform("refresh"), 50000)
  }
  function visibilityChanged() {
    clearTimeout(change)
    if (!connected || present === (document.visibilityState === "visible")) return
    change = setTimeout(() => {
      present = document.visibilityState === "visible"
      presence.perform(present ? "present" : "absent")
      if (present) startHeartbeat()
      else clearInterval(heartbeat)
    }, 5000)
  }
  document.addEventListener("visibilitychange", visibilityChanged, {signal})
}
