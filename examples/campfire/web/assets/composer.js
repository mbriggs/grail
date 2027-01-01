import {Turbo} from "./frames.js"
import {voiceNotes} from "./recording.js"
import {edit, editorFor, previewType} from "./editor.js"

// Keep the native form usable until the editor module has loaded.
export function compose(timeline, beginPost, signal) {
  timeline.addEventListener("turbo:frame-load", event => edit(event.target))
  timeline.querySelectorAll("turbo-frame").forEach(edit)
  const field = document.getElementById("composer")
  // If typing started during a slow module fetch, leave the form intact.
  if (field.value || document.activeElement === field) return
  const form = field.form
  form.id = "composer-frame"
  const toggle = form.querySelector("[aria-pressed]")
  const status = form.querySelector("[role=status]")
  const key = `composer-draft-${timeline.dataset.viewer}-${timeline.dataset.room}`
  const touch = navigator.maxTouchPoints > 0 || "ontouchstart" in window
  const editor = editorFor(field)
  previews(editor)

  const draft = composerDraft(key, editor, status)
  // Resume typing on desktop. Leave the first Tab for skip navigation on
  // an empty composer, and keep the reader's place on a permalink.
  if (!touch && timeline.dataset.anchor === "0" && !location.hash && editor.hasAttribute("value")) {
    editor.addEventListener("lexxy:initialize", () => {
      if (document.activeElement !== document.body || editor.isBlank) return
      editor.focus()
      editor.selection.placeCursorAtTheEnd()
    }, {once:true})
  }
  field.replaceWith(editor)
  const desktop = matchMedia("(min-width: 40em) and (any-hover: hover) and (pointer: fine)")
  toggle.hidden = !desktop.matches
  desktop.addEventListener("change", () => {
    toggle.hidden = !desktop.matches
    if (toggle.hidden) toolbar(false)
  }, {signal})
  timeline.dataset.replies = ""
  timeline.addEventListener("click", event => {
    if (!event.target.matches(".reply")) return
    if (!editor.isBlank && !confirm("Replace your unsent draft with this reply?")) return
    editor.value = quote(event.target.closest("article"))
    editor.focus()
    editor.selection.placeCursorAtTheEnd()
  })

  function toolbar(show) {
    toggle.setAttribute("aria-pressed", show)
    form.classList.toggle("formatting", show)
  }
  toggle.onclick = () => {
    toolbar(!form.classList.contains("formatting"))
    editor.focus()
  }

  document.addEventListener("keydown", event => {
    if (event.key !== "ArrowUp" || event.shiftKey || event.ctrlKey || event.metaKey || event.altKey) return
    // Leave arrows in other controls (including inline edits) to their owners.
    if (event.target !== document.body && !editor.contains(event.target)) return
    if (event.isComposing || editor.hasOpenPrompt || !editor.isBlank || !document.getElementById("later").hidden) return
    const mine = timeline.querySelectorAll(`[data-creator="${timeline.dataset.viewer}"]`)
    const message = mine[mine.length - 1]
    if (!message) return
    event.preventDefault()
    const draft = message.querySelector("textarea, lexxy-editor, .edit-close")
    if (draft) draft.focus()
    else message.querySelector(".edit-message").click()
  }, {capture:true, signal})

  editor.addEventListener("keydown", event => {
    if (event.key !== "Enter" || touch || event.isComposing || editor.hasOpenPrompt) return
    if (event.metaKey || event.ctrlKey || (!event.shiftKey && !form.classList.contains("formatting"))) {
      event.preventDefault()
      event.stopPropagation()
      form.requestSubmit()
    }
  }, true)

  deliver({timeline, editor, form, status, beginPost, signal, draft, resetToolbar: () => toolbar(false)})
}

function composerDraft(key, editor, status) {
  // A denied storage permission or full quota must not disable posting.
  function storage(operation) {
    try { return operation(localStorage) } catch {
      status.textContent = "Draft storage is unavailable."
    }
  }
  let saved = storage(store => store.getItem(key))
  // Only an automatic recovery carries the POST identity. Ordinary
  // drafts are editor HTML, including edits that undo back to the original.
  let recovery
  if (saved?.startsWith("{")) {
    try { recovery = JSON.parse(saved) } catch { /* Ignore a damaged recovery. */ }
  }
  if (saved) editor.setAttribute("value", recovery?.submitted ?? saved)
  editor.addEventListener("lexxy:change", () => {
    if (editor.value !== recovery?.submitted) recovery = null
    save(Boolean(recovery))
  })
  function save(automatic) {
    storage(store => {
      // Only user edits can replace a newer draft from another tab.
      if (automatic && store.getItem(key) !== saved) return
      if (editor.isBlank) {
        if (store.getItem(key) === saved) store.removeItem(key)
        saved = null
      } else {
        saved = recovery ? JSON.stringify(recovery) : editor.value
        store.setItem(key, saved)
      }
    })
  }

  return {
    restore(id, submitted) {
      recovery = {id, submitted}
      editor.value = submitted
    },
    release(id, delivered) {
      if (!recovery || recovery.id !== id) return
      const clear = delivered && editor.value === recovery.submitted
      recovery = null
      if (clear) editor.value = ""
      else save(true)
    }
  }
}

// The server has not resolved attachments or checked links yet. Copy only
// text and formatting from the inert draft, including after a reload.
function pendingBody(body, submitted, text) {
  body.textContent = text
  if (!submitted) return
  body.dataset.emojiOnly = /^(?:\p{Emoji_Presentation}|\p{Extended_Pictographic}|\uFE0F)+$/u.test(text.trim())
  const template = document.createElement("template")
  template.innerHTML = submitted
  for (const node of template.content.querySelectorAll("*")) {
    if (!node.matches("p,br,strong,b,em,i,s,del,u,code,pre,h1,blockquote,cite,ol,ul,li,table,thead,tbody,tr,th,td,span,a")) return
    const clean = node.ownerDocument.createElement(node.localName === "a" ? "span" : node.localName)
    while (node.firstChild) clean.append(node.firstChild)
    node.replaceWith(clean)
  }
  body.replaceChildren(template.content)
}

function deliver({timeline, editor, form, status, beginPost, signal, draft, resetToolbar}) {
  // Keep speculative messages out of the paged, server-owned timeline.
  const outbox = document.getElementById("outbox")
  const sounds = new Set(outbox.dataset.sounds.split(" "))
  let deliveryWarning = "Could not confirm delivery. Check the room before resending."
  const pending = new Map()
  new MutationObserver(records => {
    for (const record of records) {
      for (const node of record.addedNodes) {
        if (node.dataset?.creator === timeline.dataset.viewer) acknowledge(node.dataset.clientMessageId)
      }
    }
  }).observe(timeline, {childList:true})

  function acknowledge(id) {
    dismiss(id, true)
  }

  function dismiss(id, delivered = false) {
    draft.release(id, delivered)
    const entry = pending.get(id)
    if (!entry) return
    entry.item.remove()
    pending.delete(id)
    if (status.textContent === deliveryWarning && !outbox.querySelector("[data-unconfirmed]")) status.textContent = ""
  }

  function show(id, submitted, text) {
    const item = document.getElementById("pending-message").content.firstElementChild.cloneNode(true)
    item.dataset.clientMessageId = id
    const command = submitted && /^\/play (\w+)$/.exec(text.trim())
    const body = item.querySelector(".lexxy-content")
    const playing = command && sounds.has(command[1])
    if (playing) body.textContent = "Playing " + command[1] + "…"
    else pendingBody(body, submitted, text)
    pending.set(id, {item, submitted, text, playing})
    outbox.append(item)
    return item
  }

  function markFailed(id, item) {
    item.classList.add("message--failed")
    const entry = pending.get(id)
    if (entry?.playing) item.querySelector(".lexxy-content").textContent = entry.text
  }

  function failed(id, item, submitted, reason) {
    pending.get(id).reason = reason
    markFailed(id, item)
    if (reason) item.querySelector(".lexxy-content").textContent += reason
    else {
      item.dataset.unconfirmed = ""
      status.textContent = deliveryWarning
    }
    const [restore, close] = item.querySelectorAll("button")
    close.hidden = false
    close.onclick = () => {
      dismiss(id)
      editor.focus()
    }
    item.querySelector("progress")?.remove()
    if (submitted === null) return
    restore.hidden = false
    restore.onclick = () => {
      if (!editor.isBlank && editor.value !== submitted && !confirm("Replace your unsent draft?")) return
      editor.value = submitted
      editor.focus()
      dismiss(id)
    }
  }

  // A navigation can interrupt both acknowledgements. Keep the outbox
  // in this tab only and never retry a potentially committed POST.
  const key = `outbox-${timeline.dataset.viewer}-${timeline.dataset.room}`
  function saveOutbox() {
    try {
      const entries = []
      for (const [id, {submitted, text, reason}] of pending) {
        if (submitted !== null) entries.push([id, submitted, text, reason])
      }
      if (entries.length) sessionStorage.setItem(key, JSON.stringify(entries))
    } catch { /* Storage can be disabled. */ }
  }
  signal.addEventListener("abort", saveOutbox)
  const delivered = new Set(Array.from(timeline.children)
    .filter(node => node.dataset.creator === timeline.dataset.viewer)
    .map(node => node.dataset.clientMessageId))
  for (const id of delivered) acknowledge(id)
  try {
    const saved = sessionStorage.getItem(key)
    if (saved) {
      sessionStorage.removeItem(key)
      for (const [id, submitted, text, reason] of JSON.parse(saved)) {
        if (!delivered.has(id)) failed(id, show(id, submitted, text), submitted, reason)
      }
    }
  } catch { /* Ignore unavailable storage or a damaged outbox. */ }

  // No signal here. Leaving the page is one reason for handing over a draft.
  timeline.addEventListener("orphaned-draft", event => {
    event.preventDefault()
    const {value, text, reason} = event.detail
    const id = crypto.randomUUID?.() ?? String(Math.random())
    failed(id, show(id, value, text), value, reason)
  })

  const {takeFiles, add} = attachments(form, timeline, signal)
  const stopRecording = voiceNotes(form, add, signal)
  // Send text without waiting for an upload. Preserve order within each queue.
  const uploads = {tail: Promise.resolve(), size: 0}
  const messages = {tail: Promise.resolve(), size: 0}
  form.addEventListener("submit", async event => {
    event.preventDefault()
    const recording = stopRecording?.()
    if (recording) {
      const draft = editor.value
      if (!await recording.catch(() => false)) return
      if (draft !== editor.value || form.inert) return
    }
    const files = takeFiles()
    if (editor.isBlank && !files.length) return
    status.textContent = outbox.querySelector("[data-unconfirmed]") ? deliveryWarning : ""
    for (const file of files) send(file)
    if (!editor.isBlank) send()
    editor.value = ""
    resetToolbar()
    editor.focus()
  })

  function send(file) {
    const id = crypto.getRandomValues(new Uint32Array(4)).join("-")
    const submitted = file ? null : editor.value
    const body = file ? new FormData() : new URLSearchParams(new FormData(form))
    if (file) {
      body.set("authenticity_token", form.elements.authenticity_token.value)
      body.set("message[attachment]", file)
    }
    body.set("message[client_message_id]", id)
    const item = show(id, submitted, file?.name ?? editor.querySelector("[contenteditable=true]").innerText)
    item.scrollIntoView({block:"nearest"})
    const {limit, limitLabel} = form.querySelector("#files").dataset
    if (file && Number(limit) > 0 && file.size > Number(limit)) {
      failed(id, item, null, " is larger than " + limitLabel)
      return
    }
    form.setAttribute("aria-busy", "true")
    const queue = file ? uploads : messages
    queue.size++
    queue.tail = queue.tail.then(async () => {
      try {
        const confirmPost = beginPost(id)
        const response = file ? await upload(form.action, body, item) : await fetch(form.action, {
          method: "POST", body, headers: {Accept:"text/vnd.turbo-stream.html"},
          signal: AbortSignal.timeout(10000)
        })
        if (signal.aborted) return
        if (response.redirected) return location.assign(response.url)
        // A password change in another tab can reconnect Cable while this
        // form still has the old CSRF token. Only a new page refreshes it.
        if (response.status === 403) {
          deliveryWarning = "Could not confirm delivery. Reload the room and check before resending."
          throw new Error("Message forbidden")
        }
        const type = response.headers.get("Content-Type")?.split(";")[0]
        if (file && response.status === 422 && type === "text/plain") {
          const reason = await response.text()
          if (!signal.aborted && pending.has(id)) failed(id, item, null, reason && ": " + reason)
          return
        }
        if (type !== "text/vnd.turbo-stream.html") {
          throw new Error("Unexpected message response")
        }
        const stream = await response.text()
        if (signal.aborted) return
        if (response.status === 404) {
          markFailed(id, item)
          item.querySelector("progress")?.remove()
          Turbo.renderStreamMessage(stream)
          return
        }
        if (!response.ok) throw new Error("Message rejected")
        if (pending.has(id)) confirmPost(stream)
        acknowledge(id)
      } catch {
        if (signal.aborted || !pending.has(id)) return
        failed(id, item, submitted)
        if (!file && editor.isBlank && messages.size === 1) {
          draft.restore(id, submitted)
        }
      } finally {
        queue.size--
        if (!uploads.size && !messages.size) form.removeAttribute("aria-busy")
      }
    })
  }
}

function attachments(form, timeline, signal) {
  const input = form.querySelector("#files")
  const picker = form.querySelector("#attach")
  const list = form.querySelector("#picked-files")
  const files = []
  picker.hidden = false
  picker.onclick = () => input.click()
  input.onchange = () => {
    add(input.files)
    input.value = ""
  }
  form.addEventListener("paste", event => {
    if (!event.clipboardData?.files.length) return
    event.preventDefault()
    event.stopImmediatePropagation()
    add(event.clipboardData.files)
  }, {capture:true, signal})
  // Prevent a dropped file from replacing the page. Only the message
  // history and composer accept attachments for this room.
  const accepts = target => timeline.contains(target) || form.contains(target)
  document.addEventListener("dragover", event => {
    if (!event.dataTransfer.types.includes("Files")) return
    event.preventDefault()
    event.dataTransfer.dropEffect = accepts(event.target) ? "copy" : "none"
  }, {signal})
  document.addEventListener("drop", event => {
    if (!event.dataTransfer.files.length) return
    event.preventDefault()
    if (accepts(event.target)) add(event.dataTransfer.files)
  }, {signal})
  signal.addEventListener("abort", takeFiles)
  function add(items) {
    // Insert only new entries. Rebuilding the list stops audio playback.
    for (const file of items) {
      const entry = pendingFile(file, Number(input.dataset.limit))
      entry.node.querySelector("button").onclick = () => {
        files.splice(files.indexOf(entry), 1)
        entry.release()
      }
      const next = files.findIndex(other => file.name.localeCompare(other.file.name) < 0)
      const index = next < 0 ? files.length : next
      list.insertBefore(entry.node, files[index]?.node ?? null)
      files.splice(index, 0, entry)
    }
  }
  function takeFiles() {
    return files.splice(0).map(entry => {
      entry.release()
      return entry.file
    })
  }
  return {add, takeFiles}
}

function pendingFile(file, limit) {
  const node = document.getElementById("picked-file").content.firstElementChild.cloneNode(true)
  const button = node.querySelector("button")
  button.setAttribute("aria-label", "Remove " + file.name)
  button.title = file.name
  const [stem, extension] = button.querySelector("bdi").children
  const dot = file.name.lastIndexOf(".")
  const split = dot > 0 ? dot : file.name.length
  stem.textContent = file.name.slice(0, split)
  extension.textContent = file.name.slice(split)
  const thumbnail = button.querySelector(".file-thumbnail")
  let url
  if (file.type.startsWith("audio/")) {
    const player = document.createElement("campfire-audio")
    player.dataset.name = file.name
    const audio = document.createElement("audio")
    audio.controls = true
    url = URL.createObjectURL(file)
    audio.src = url
    player.append(audio)
    thumbnail.remove()
    node.prepend(player)
  } else if (file.type.startsWith("image/") && !(limit > 0 && file.size > limit)) {
    const image = new Image()
    image.alt = ""
    image.loading = "lazy"
    image.onerror = () => image.remove()
    url = URL.createObjectURL(file)
    image.src = url
    thumbnail.append(image)
  }
  function release() {
    node.remove()
    if (url) URL.revokeObjectURL(url)
  }
  return {node, file, release}
}

function upload(url, body, item) {
  const progress = document.createElement("progress")
  item.append(progress)
  return new Promise((resolve, reject) => {
    const request = new XMLHttpRequest()
    request.open("POST", url)
    request.timeout = 60000
    request.setRequestHeader("Accept", "text/vnd.turbo-stream.html")
    request.upload.onprogress = event => {
      if (event.lengthComputable) progress.value = event.loaded / event.total
    }
    request.onerror = request.ontimeout = request.onabort = reject
    request.onload = () => {
      if (request.responseURL !== url || ![200, 403, 404, 422].includes(request.status)) return reject()
      resolve(new Response(request.responseText, {
        status: request.status, headers: {"Content-Type":request.getResponseHeader("Content-Type") || ""}
      }))
    }
    request.send(body)
  })
}

function previews(editor) {
  let pending
  editor.addEventListener("lexxy:insert-link", async ({detail: {url, insertBelowLink}}) => {
    pending?.abort()
    const request = pending = new AbortController()
    try {
      const response = await fetch("/unfurl_link", {
        method:"POST", signal:request.signal, body:JSON.stringify({url}),
        headers:{"Content-Type":"application/json", "X-CSRF-Token":document.querySelector('meta[name="csrf-token"]').content}
      })
      if (response.status !== 200) return
      const {content, sgid} = await response.json()
      if (editor.isConnected && !request.signal.aborted && content && sgid) {
        insertBelowLink(content, {attachment:{contentType:previewType, sgid}})
      }
    } catch {
      // An unavailable preview leaves the original pasted link in place.
    }
  })
}

function quote(message) {
  const body = message.querySelector("[dir=auto]").cloneNode(true)
  const linkPreview = body.querySelector(".og-embed a")?.href
  for (const card of body.querySelectorAll(".og-embed")) card.remove()
  if (linkPreview && !body.textContent.trim()) body.textContent = linkPreview
  for (const mention of body.querySelectorAll(".mention")) {
    mention.replaceWith(mention.textContent.trim())
  }
  for (const emoji of body.querySelectorAll("img.custom-emoji")) emoji.replaceWith(emoji.alt)
  const cite = document.createElement("cite")
  const link = document.createElement("a")
  link.href = message.querySelector(".permalink").href
  link.textContent = "#"
  cite.append(message.querySelector(".message__author").textContent, " ", link)
  return `<blockquote>${body.innerHTML}</blockquote>${cite.outerHTML}<p><br></p>`
}
