import {Turbo} from "./frames.js"
import {voiceNotes} from "./recording.js"
import {configure, Extension, Lexical} from "./lexxy.min.js"

// Once Campfire's citation node keeps attribution through edits and reloads.
class CiteNode extends Lexical.ElementNode {
  static getType() { return "cite" }
  static clone(node) { return new CiteNode(node.__key) }
  static importJSON(data) { return new CiteNode().updateFromJSON(data) }
  static importDOM() {
    return {cite: () => ({conversion: () => ({node:new CiteNode()}), priority:1})}
  }
  exportJSON() { return {...super.exportJSON(), type:"cite"} }
  createDOM() { return document.createElement("cite") }
  updateDOM() { return false }
  exportDOM() { return {element:this.createDOM()} }
}

class Citations extends Extension {
  get allowedElements() { return ["cite"] }
  get lexicalExtension() {
    return this.defineExtension({name:"campfire/citations", nodes:[CiteNode]})
  }
}

configure({
  global: {attachmentContentTypeNamespace:"campfire", extensions:[Citations]},
  default: {toolbar:{attachments:false}, headings:["h1"]}
})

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

  // A denied storage permission or full quota must not disable posting.
  function storage(operation) {
    try { return operation(localStorage) } catch {
      status.textContent = "Draft storage is unavailable."
    }
  }
  let saved = storage(store => store.getItem(key))
  if (saved) editor.setAttribute("value", saved)
  editor.addEventListener("lexxy:change", () => {
    storage(store => {
      // Another tab may have saved a newer draft while this one sent.
      if (editor.isBlank) {
        if (store.getItem(key) === saved) store.removeItem(key)
        saved = null
      } else {
        saved = editor.value
        store.setItem(key, saved)
      }
    })
  })
  field.replaceWith(editor)
  toggle.hidden = false
  timeline.dataset.replies = ""
  let reply = 0
  timeline.addEventListener("click", async event => {
    if (!event.target.matches(".reply")) return
    if (!editor.isBlank && !confirm("Replace your unsent draft with this reply?")) return
    const request = ++reply
    const button = event.target
    button.disabled = true
    const draft = editor.value
    try {
      const content = await quote(button.closest("article"))
      if (request !== reply || !editor.isConnected || editor.value !== draft) return
      editor.value = content
    } catch {
      if (request === reply && editor.isConnected) status.textContent = "Could not quote this file. Try again."
      return
    } finally {
      button.disabled = false
    }
    editor.focus()
    editor.selection.placeCursorAtTheEnd()
  })

  function toolbar(show) {
    toggle.setAttribute("aria-pressed", show)
    form.classList.toggle("formatting", show)
    editor.focus()
  }
  toggle.onclick = () => toolbar(!form.classList.contains("formatting"))

  editor.addEventListener("keydown", event => {
    if (event.isComposing || editor.hasOpenPrompt) return
    if (event.key === "ArrowUp" && editor.isBlank && document.getElementById("later").hidden) {
      const mine = timeline.querySelectorAll(`[data-creator="${timeline.dataset.viewer}"]`)
      const message = mine[mine.length - 1]
      if (!message) return
      event.preventDefault()
      const draft = message.querySelector("textarea, lexxy-editor, .edit-close")
      if (draft) draft.focus()
      else message.querySelector(".edit-message").click()
    }
    if (event.key !== "Enter" || touch) return
    if (event.metaKey || event.ctrlKey || (!event.shiftKey && !form.classList.contains("formatting"))) {
      event.preventDefault()
      event.stopPropagation()
      form.requestSubmit()
    }
  }, true)

  deliver(timeline, editor, form, status, beginPost, signal, () => toolbar(false))
}

function deliver(timeline, editor, form, status, beginPost, signal, resetToolbar) {
  // Keep speculative messages out of the paged, server-owned timeline.
  const outbox = document.getElementById("outbox")
  const sounds = new Set(outbox.dataset.sounds.split(" "))
  const deliveryWarning = "Could not confirm delivery. Check the room before resending."
  const pending = new Map()
  new MutationObserver(records => {
    if (!pending.size) return
    for (const record of records) {
      for (const node of record.addedNodes) {
        if (node.dataset?.creator === timeline.dataset.viewer) acknowledge(node.dataset.clientMessageId)
      }
    }
  }).observe(timeline, {childList:true})

  function acknowledge(id) {
    const entry = pending.get(id)
    if (!entry) return
    entry.item.remove()
    pending.delete(id)
    if (status.textContent === deliveryWarning && !outbox.querySelector(".message--failed")) status.textContent = ""
  }

  function show(id, submitted, text) {
    const item = document.getElementById("pending-message").content.firstElementChild.cloneNode(true)
    item.dataset.clientMessageId = id
    const command = submitted && /^\/play (\w+)$/.exec(text.trim())
    item.querySelector(".lexxy-content").textContent = command && sounds.has(command[1]) ? "Playing " + command[1] + "…" : text
    pending.set(id, {item, submitted, text})
    outbox.append(item)
    return item
  }

  function markFailed(id, item) {
    item.classList.add("message--failed")
    const entry = pending.get(id)
    if (entry?.submitted) item.querySelector(".lexxy-content").textContent = entry.text
  }

  function failed(id, item, submitted) {
    status.textContent = deliveryWarning
    markFailed(id, item)
    const [restore, dismiss] = item.querySelectorAll("button")
    dismiss.hidden = false
    dismiss.onclick = () => acknowledge(id)
    item.querySelector("progress")?.remove()
    if (submitted === null) return
    restore.hidden = false
    restore.onclick = () => {
      if (!editor.isBlank && editor.value !== submitted && !confirm("Replace your unsent draft?")) return
      editor.value = submitted
      editor.focus()
      acknowledge(id)
    }
  }

  // A navigation can interrupt both acknowledgements. Keep the outbox
  // in this tab only and never retry a potentially committed POST.
  const key = `outbox-${timeline.dataset.viewer}-${timeline.dataset.room}`
  function saveOutbox() {
    try {
      const entries = []
      for (const [id, {submitted, text}] of pending) {
        if (submitted !== null && submitted !== editor.value) entries.push([id, submitted, text])
      }
      if (entries.length) sessionStorage.setItem(key, JSON.stringify(entries))
    } catch { /* Storage can be disabled. */ }
  }
  addEventListener("pagehide", saveOutbox, {signal})
  signal.addEventListener("abort", saveOutbox)
  try {
    const saved = sessionStorage.getItem(key)
    if (saved) {
      sessionStorage.removeItem(key)
      const delivered = new Set(Array.from(timeline.children)
        .filter(node => node.dataset.creator === timeline.dataset.viewer)
        .map(node => node.dataset.clientMessageId))
      for (const [id, submitted, text] of JSON.parse(saved)) {
        if (!delivered.has(id)) failed(id, show(id, submitted, text), submitted)
      }
    }
  } catch { /* Ignore unavailable storage or a damaged outbox. */ }

  const {takeFiles, add} = attachments(form, editor, signal)
  const stopRecording = voiceNotes(form, add, signal)
  let queue = Promise.resolve()
  let sending = 0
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
    status.textContent = ""
    for (const file of files) send(file)
    if (!editor.isBlank) send()
    editor.value = ""
    resetToolbar()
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
      item.querySelector(".lexxy-content").textContent += " is larger than " + limitLabel
      failed(id, item, null)
      return
    }
    form.setAttribute("aria-busy", "true")
    sending++
    queue = queue.then(async () => {
      try {
        const confirmPost = beginPost(id)
        const response = file ? await upload(form.action, body, item) : await fetch(form.action, {
          method: "POST", body, headers: {Accept:"text/vnd.turbo-stream.html"},
          signal: AbortSignal.timeout(10000)
        })
        if (signal.aborted) return
        if (response.redirected) return location.assign(response.url)
        if (!response.headers.get("Content-Type")?.startsWith("text/vnd.turbo-stream.html")) {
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
        if (!pending.has(id)) return
        failed(id, item, submitted)
        if (!file && editor.isBlank && sending === 1) editor.value = submitted
      } finally {
        if (--sending === 0) form.removeAttribute("aria-busy")
      }
    })
  }
}

function attachments(form, editor, signal) {
  const input = form.querySelector("#files")
  const picker = form.querySelector("#attach")
  const list = form.querySelector("#picked-files")
  const files = []
  const previews = new Map()
  picker.hidden = false
  picker.onclick = () => input.click()
  input.onchange = () => {
    add(input.files)
    input.value = ""
  }
  editor.addEventListener("paste", event => {
    if (!event.clipboardData?.files.length) return
    event.preventDefault()
    event.stopImmediatePropagation()
    add(event.clipboardData.files)
  }, true)
  document.addEventListener("dragover", event => {
    if (event.dataTransfer.types.includes("Files")) event.preventDefault()
  }, {signal})
  document.addEventListener("drop", event => {
    if (!event.dataTransfer.files.length) return
    event.preventDefault()
    add(event.dataTransfer.files)
  }, {signal})
  signal.addEventListener("abort", takeFiles)
  function add(items) {
    files.push(...items)
    files.sort((a,b) => a.name.localeCompare(b.name))
    list.replaceChildren(...files.map(file => {
      const button = document.createElement("button")
      button.type = "button"
      button.textContent = file.name + " ×"
      button.setAttribute("aria-label", "Remove " + file.name)
      const item = document.createElement("div")
      if (file.type.startsWith("audio/")) {
        const player = document.createElement("campfire-audio")
        player.dataset.name = file.name
        const audio = document.createElement("audio")
        audio.controls = true
        if (!previews.has(file)) previews.set(file, URL.createObjectURL(file))
        audio.src = previews.get(file)
        player.append(audio)
        item.append(player)
      }
      button.onclick = () => {
        files.splice(files.indexOf(file), 1)
        item.remove()
        if (previews.has(file)) URL.revokeObjectURL(previews.get(file))
        previews.delete(file)
      }
      item.append(button)
      return item
    }))
  }
  function takeFiles() {
    list.replaceChildren()
    for (const url of previews.values()) URL.revokeObjectURL(url)
    previews.clear()
    return files.splice(0)
  }
  return {add, takeFiles}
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
      if (request.responseURL !== url || ![200, 404].includes(request.status)) return reject()
      resolve(new Response(request.responseText, {
        status: request.status, headers: {"Content-Type":request.getResponseHeader("Content-Type") || ""}
      }))
    }
    request.send(body)
  })
}

function editorFor(field) {
  const editor = document.createElement("lexxy-editor")
  editor.className = "lexxy-content"
  // Lexxy mounts its editable element before the first animation frame.
  // It discards keystrokes during that interval. Expose the field only
  // when its backing editor can accept input.
  editor.inert = true
  editor.addEventListener("lexxy:initialize", () => {
    editor.inert = false
    editor.id = field.id
  }, {once:true})
  editor.setAttribute("name", field.name)
  editor.setAttribute("aria-label", field.labels[0].textContent)
  editor.setAttribute("rows", "1")
  editor.setAttribute("remote-images", "false")
  const stream = document.querySelector("[data-stream]").dataset
  const prompts = [["@", "mention", "/autocompletable/users?room_id=" + encodeURIComponent(stream.room)]]
  if (stream.emoji === "true") prompts.push([":", "custom-emoji", "/autocompletable/custom_emojis"])
  for (const [trigger, name, src] of prompts) {
    const prompt = document.createElement("lexxy-prompt")
    prompt.setAttribute("trigger", trigger)
    prompt.setAttribute("name", name)
    prompt.setAttribute("src", src)
    prompt.setAttribute("remote-filtering", "true")
    prompt.setAttribute("empty-results", "No matches")
    editor.append(prompt)
  }
  editor.setAttribute("permitted-attachment-types", "application/vnd.campfire.mention application/vnd.campfire.custom-emoji application/vnd.campfire.file " + previewType)
  if (field.value) editor.setAttribute("value", field.value)
  return editor
}

function edit(frame) {
  const field = frame.querySelector(".message__body-content--editing textarea")
  // Rejected source is plain text and must never become editor HTML.
  if (!field || field.hasAttribute("aria-invalid") || field.value !== field.defaultValue) return
  const editor = editorFor(field)
  editor.addEventListener("lexxy:initialize", () => editor.focus(), {once:true})
  field.replaceWith(editor)
}

const previewType = "application/vnd.actiontext.opengraph-embed"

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

async function quote(message) {
  const body = message.querySelector("[dir=auto]").cloneNode(true)
  for (const prior of body.querySelectorAll(".quoted-file")) prior.replaceWith(prior.textContent)
  const file = body.querySelector("message-file")
  if (file) {
    const link = file.querySelector("a[download]")
    const url = new URL(link.href)
    url.searchParams.set("quote", file.dataset.file)
    const response = await fetch(url, {redirect:"error"})
    if (!response.ok) throw new Error("File unavailable")
    const slot = document.createElement("action-text-attachment")
    slot.setAttribute("sgid", await response.text())
    slot.setAttribute("content-type", "application/vnd.campfire.file")
    const name = document.createElement("span")
    name.textContent = link.download
    slot.setAttribute("content", name.outerHTML)
    file.replaceWith(slot)
  }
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
