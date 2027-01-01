import {combobox, placePrompt} from "./combobox.js"
import "./frames.js"

// WebKit can report a touch as a mouse click. Remember the preceding
// pointer release, but wait for the click so the link doesn't take focus.
let tappedLink
document.addEventListener("pointerup", event => {
  tappedLink = event.pointerType === "touch" && event.target.closest(".new-boost, .boost-add")
})

// Touch keyboards need focus during the tap. Let Turbo load the authorized
// form as usual, carrying over anything typed while the request was in flight.
document.addEventListener("click", event => {
  const link = tappedLink
  tappedLink = null
  if (!link || !event.detail || !link.contains(event.target)) return
  const frame = document.getElementById(link.dataset.turboFrame)
  if (!frame || frame.querySelector("input")) return
  const draft = document.createElement("input")
  draft.className = "boost-draft"
  draft.setAttribute("aria-label", "Add a boost")
  draft.autocomplete = "off"
  draft.setAttribute("autocorrect", "off")
  draft.addEventListener("compositionstart", () => draft.dataset.composing = "")
  for (const name of ["compositionend", "blur"]) {
    draft.addEventListener(name, () => delete draft.dataset.composing)
  }
  frame.append(draft)
  draft.focus()
})

// The keyboard can resize the room before or after Turbo replaces the draft.
// The room's scroll padding leaves space for the header and composer.
function revealBoost() {
  const field = document.activeElement
  if (!field?.matches(".boost-draft, .boost-form input")) return
  field.scrollIntoView({block:"nearest"})
  if (field.ariaExpanded === "true") placePrompt(field.form.querySelector("[role=listbox]"))
}
window.addEventListener("resize", revealBoost)
window.visualViewport?.addEventListener("resize", revealBoost)
document.addEventListener("focusin", revealBoost)

document.addEventListener("turbo:fetch-request-error", event => {
  event.target.querySelector(":scope > .boost-draft")?.remove()
})

document.addEventListener("turbo:before-frame-render", event => {
  const draft = event.target.querySelector(":scope > .boost-draft")
  if (!draft) return
  const input = event.detail.newFrame.querySelector(".boost-form input[role=combobox]")
  if (!input) return
  // Replacing the field commits the unfinished syllable. Wait for the
  // keyboard to supply the chosen text or the reader to leave the field.
  if (draft.hasAttribute("data-composing")) {
    event.preventDefault()
    draft.addEventListener("compositionend", event.detail.resume, {once:true})
    draft.addEventListener("blur", event.detail.resume, {once:true})
  }
  // Turbo replaces the draft on the next frame and autofocuses a frame
  // later. Transfer the live selection and focus together at replacement.
  const render = event.detail.render
  event.detail.render = (frame, next) => {
    const focused = document.activeElement === draft
    input.autofocus = false
    input.value = draft.value
    input.setSelectionRange(draft.selectionStart, draft.selectionEnd, draft.selectionDirection)
    render(frame, next)
    if (focused) input.focus()
  }
})

// The same markup reaches every viewer through history and the live stream.
customElements.define("message-boost", class extends HTMLElement {
  connectedCallback() {
    if (this.dataset.booster !== this.closest("[data-viewer]")?.dataset.viewer) return
    const content = this.querySelector(".boost-content")
    const form = this.querySelector(".boost-delete")
    content.disabled = false
    content.setAttribute("aria-describedby", "boost-delete-help")
    content.setAttribute("aria-expanded", String(!form.hidden))
    content.onclick = () => {
      form.hidden = !form.hidden
      content.setAttribute("aria-expanded", String(!form.hidden))
      if (!form.hidden) form.querySelector("button").focus()
    }
    form.onkeydown = event => {
      if (event.key !== "Escape") return
      content.click()
      content.focus()
    }
  }
})

// A frame can accept input before Turbo announces its load. Bind on
// first focus so each field owns its request and selection immediately.
document.addEventListener("focusin", event => {
  const input = event.target
  if (!input.matches(".boost-form input[role=combobox]") || input.dataset.ready) return
  input.dataset.ready = "true"
  let start
  combobox(input, async signal => {
    const prefix = input.value.slice(0,input.selectionStart)
    const match = prefix.match(/(?:^|\s):([^:\s]*)$/)
    if (!match) return
    start = prefix.lastIndexOf(":")
    const response = await fetch(input.dataset.src + "?" + new URLSearchParams({filter:match[1]}), {signal})
    if (!response.ok || response.redirected) return
    const doc = new DOMParser().parseFromString(await response.text(), "text/html")
    return Array.from(doc.querySelectorAll("lexxy-prompt-item"), prompt => ({
      label: prompt.querySelector("template[type=menu]").content,
      text: prompt.querySelector("template[type=text]").content.textContent.trim()
    }))
  }, item => {
    input.setRangeText(item.text, start, input.selectionStart, "end")
  }, () => input.form.querySelector(".boost-cancel").click())
})
