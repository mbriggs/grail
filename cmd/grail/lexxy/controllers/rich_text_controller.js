import { Controller } from "@hotwired/stimulus"

// Shows an editor in place of a textarea that holds HTML. The textarea stays in the form,
// hidden, and gets what the editor writes. Without JavaScript it's an ordinary textarea.
//
//   {{ f.Row("body", data: {controller: "rich-text"}) }}
//
// The server decides what may be saved. Turn off here what it would remove. Lexxy can't
// turn off its other buttons, so hide those with CSS. Attachments need your own upload code.
const settings = {
  attachments: false,
  "remote-images": false,
  tables: false,
  "code-blocks": false,
  "inline-code": false,
}

export default class extends Controller {
  // Attributes for one editor, such as {"tables": true, "headings": ["h2"]}. See the Lexxy documentation.
  static values = { options: Object }

  async connect() {
    // What somebody typed while this script was loading is text, and not HTML.
    const field = this.element
    const typed = () => field.value !== field.defaultValue && !field.hasAttribute("data-rich-text-edited")
    if (typed() || field.disabled || field.readOnly) return
    let lexxy
    try {
      lexxy = await import("/assets/lexxy.min.js")
    } catch (error) {
      console.error("The editor didn't load", error)
      return
    }
    if (field.isConnected && !this.editor && !typed()) this.show(lexxy)
  }

  // Turbo keeps a copy of the page, which has to hold the textarea and not the editor.
  disconnect() {
    this.hide()
  }

  show(lexxy) {
    const field = this.element, editor = document.createElement("lexxy-editor")
    for (const [name, value] of Object.entries({ ...settings, ...this.optionsValue })) editor.setAttribute(name, typeof value === "string" ? value : JSON.stringify(value))
    for (const name of ["placeholder", "rows", "aria-describedby", "aria-invalid", "aria-label", "aria-labelledby"]) {
      if (field.hasAttribute(name)) editor.setAttribute(name, field.getAttribute(name))
    }
    const label = [...field.labels].map(label => label.textContent.trim()).join(" ")
    if (label && !field.hasAttribute("aria-labelledby")) editor.setAttribute("aria-label", label)
    if (field.required) editor.setAttribute("aria-required", "true")
    editor.setAttribute("value", field.value)
    editor.toggleAttribute("data-turbo-permanent", true) // A morph would remove what isn't in its HTML.
    editor.inert = true // It loses what is typed before it's ready.

    this.editor = editor
    this.listening = new AbortController()
    const on = (target, event, action, options) => target.addEventListener(event, action, { signal: this.listening.signal, ...options })
    on(editor, "lexxy:initialize", () => this.ready(lexxy), { once: true })
    on(editor, "lexxy:change", () => this.save())
    on(field, "turbo:before-morph-element", event => event.preventDefault())
    on(document, "turbo:before-cache", () => this.hide())
    if (field.form) {
      on(field.form, "submit", () => this.save(), { capture: true })
      on(field.form, "reset", () => setTimeout(() => this.load(field.defaultValue)))
    }
    for (const label of field.labels) on(label, "click", () => editor.focus())
    field.after(editor)
  }

  ready(lexxy) {
    const field = this.element, focused = document.activeElement === field
    this.saved = this.editor.value
    this.required = field.required
    field.required = false // The browser can't point at a hidden field. The server checks it.
    field.hidden = true
    // The link panel keeps a bad address after it closes, which would stop the form from being sent.
    for (const input of this.editor.querySelectorAll("lexxy-link-dropdown input")) input.setAttribute("form", "")
    this.editor.inert = false
    if (focused) this.editor.focus()
    this.dispatch("ready", { detail: { editor: this.editor, lexxy } })
  }

  // The editor writes HTML in its own way. Older HTML stays as it is until somebody edits.
  save() {
    if (!this.element.hidden || this.editor.value === this.saved) return
    this.element.value = this.saved = this.editor.value
    this.element.toggleAttribute("data-rich-text-edited", true)
    this.element.dispatchEvent(new Event("input", { bubbles: true }))
  }

  load(html) {
    if (!this.editor) return
    this.editor.value = html
    this.saved = this.editor.value
    this.element.value = html
    this.element.toggleAttribute("data-rich-text-edited", false)
  }

  hide() {
    if (!this.editor) return
    if (this.element.hidden) {
      this.save()
      this.element.hidden = false
      this.element.required = this.required
    }
    this.listening.abort()
    this.editor.remove()
    this.editor = null
  }
}
