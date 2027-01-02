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

export function editorFor(field) {
  const editor = document.createElement("lexxy-editor")
  editor.className = "lexxy-content"
  // Lexxy mounts its editable element before the first animation frame.
  // It discards keystrokes during that interval. Expose the field only
  // when its backing editor can accept input.
  editor.inert = true
  editor.addEventListener("lexxy:initialize", () => {
    editor.inert = false
    editor.id = field.id
    // A bad address left in the closed link panel would keep the message from being sent.
    for (const input of editor.querySelectorAll("lexxy-link-dropdown input")) input.setAttribute("form", "")
  }, {once:true})
  editor.setAttribute("name", field.name)
  editor.setAttribute("aria-label", field.labels[0].textContent)
  editor.setAttribute("rows", "1")
  editor.setAttribute("remote-images", "false")
  // Lexxy leaves the lists for people and emoji without a name.
  new MutationObserver(() => {
    for (const menu of editor.querySelectorAll(":scope > [role=listbox]:not([aria-label])")) menu.setAttribute("aria-label", "Suggestions")
  }).observe(editor, {childList:true})
  editor.append(field.form.querySelector("template[data-prompts]").content.cloneNode(true))
  editor.setAttribute("permitted-attachment-types", "application/vnd.campfire.mention application/vnd.campfire.custom-emoji application/vnd.campfire.file " + previewType)
  if (field.value) editor.setAttribute("value", field.value)
  return editor
}

export function edit(frame) {
  const field = frame.querySelector(".message__body-content--editing textarea")
  // Rejected source is plain text and must never become editor HTML.
  if (!field || field.getAttribute("aria-invalid") === "true" || field.value !== field.defaultValue) return
  const editor = editorFor(field)
  editor.addEventListener("lexxy:initialize", () => {
    const input = editor.querySelector("[contenteditable=true]")
    input.setAttribute("aria-describedby", field.getAttribute("aria-describedby"))
    editor.focus()
  }, {once:true})
  field.replaceWith(editor)
}

export const previewType = "application/vnd.actiontext.opengraph-embed"
