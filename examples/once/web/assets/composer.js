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
export function compose(timeline, receive) {
  timeline.addEventListener("turbo:frame-load", event => edit(event.target))
  timeline.querySelectorAll("turbo-frame").forEach(edit)
  const field = document.getElementById("composer")
  // If typing started during a slow module fetch, leave the form intact.
  if (field.value || document.activeElement === field) return
  const form = field.form
  const send = form.querySelector("[type=submit]")
  const toggle = form.querySelector("[aria-pressed]")
  const status = form.querySelector("[role=status]")
  const key = `composer-draft-${timeline.dataset.viewer}-${timeline.dataset.room}`
  const touch = navigator.maxTouchPoints > 0 || "ontouchstart" in window
  const editor = editorFor(field)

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
      const draft = message.querySelector("textarea, lexxy-editor")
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

  form.addEventListener("submit", async event => {
    event.preventDefault()
    if (send.disabled || editor.isBlank) return
    const submitted = editor.value
    const body = new URLSearchParams(new FormData(form))
    send.disabled = true
    status.textContent = ""
    try {
      const response = await fetch(form.action, {
        method: "POST", body, headers: {Accept:"text/vnd.turbo-stream.html"}
      })
      if (response.redirected) return location.assign(response.url)
      if (!response.ok || !response.headers.get("Content-Type")?.startsWith("text/vnd.turbo-stream.html")) {
        throw new Error("Message rejected")
      }
      receive(await response.text())
      // Typing can continue during the request. Keep newer work.
      if (editor.value === submitted) {
        editor.value = ""
        toolbar(false)
      }
    } catch {
      status.textContent = "Could not confirm delivery. Check the room before resending."
    } finally {
      send.disabled = false
    }
  })
}

function editorFor(field) {
  const editor = document.createElement("lexxy-editor")
  editor.id = field.id
  editor.setAttribute("name", field.name)
  editor.setAttribute("rows", "1")
  editor.setAttribute("remote-images", "false")
  const prompt = document.createElement("lexxy-prompt")
  prompt.setAttribute("trigger", "@")
  prompt.setAttribute("name", "mention")
  prompt.setAttribute("src", "/rooms/" + document.querySelector("[data-stream]").dataset.room + "/mentions")
  prompt.setAttribute("remote-filtering", "true")
  prompt.setAttribute("empty-results", "No matches")
  editor.append(prompt)
  editor.setAttribute("permitted-attachment-types", "application/vnd.campfire.mention")
  if (field.value) editor.setAttribute("value", field.value)
  return editor
}

function edit(frame) {
  const field = frame.querySelector(".message__body-content--editing textarea")
  if (!field || field.value !== field.defaultValue) return
  const editor = editorFor(field)
  field.replaceWith(editor)
  editor.focus()
}

function quote(message) {
  const body = message.querySelector("[dir=auto]").cloneNode(true)
  for (const mention of body.querySelectorAll(".mention")) {
    mention.replaceWith(mention.textContent.trim())
  }
  const cite = document.createElement("cite")
  const link = document.createElement("a")
  link.href = message.querySelector(".permalink").href
  link.textContent = "#"
  cite.append(message.querySelector(".message__author").textContent, " ", link)
  return `<blockquote>${body.innerHTML}</blockquote>${cite.outerHTML}<p><br></p>`
}
