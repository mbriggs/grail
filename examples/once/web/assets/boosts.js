import "./frames.js"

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
  }
})

// Materialize the shared reaction menu only when opened.
document.addEventListener("toggle", event => {
  const menu = event.target
  if (!menu.matches(".quick-menu[open]") || menu.querySelector("form")) return
  const form = document.getElementById("quick-boosts").content.firstElementChild.cloneNode(true)
  form.action = "/messages/" + menu.closest("article").dataset.messageId + "/boosts"
  menu.append(form)
}, true)

// A frame can accept input before Turbo announces its load. Bind on
// first focus so each field owns its request and selection immediately.
document.addEventListener("focusin", event => {
  const input = event.target
  if (!input.matches(".boost-form input[role=combobox]") || input.dataset.ready) return
  input.dataset.ready = "true"
  const menu = input.form.querySelector("[role=listbox]")
  let pending, selected, start

  function close() {
    pending?.abort()
    menu.replaceChildren()
    menu.classList.remove("lexxy-prompt-menu--visible")
    input.setAttribute("aria-expanded", "false")
    input.removeAttribute("aria-activedescendant")
    selected = null
  }

  function select(item) {
    selected?.setAttribute("aria-selected", "false")
    selected = item
    item.setAttribute("aria-selected", "true")
    input.setAttribute("aria-activedescendant", item.id)
    item.scrollIntoView({block:"nearest"})
  }

  function insert(item) {
    input.setRangeText(item.dataset.text, start, input.selectionStart, "end")
    input.focus()
    close()
  }

  input.addEventListener("input", async () => {
    close()
    const prefix = input.value.slice(0,input.selectionStart)
    const match = prefix.match(/(?:^|\s):([^:\s]*)$/)
    if (!match) return
    start = prefix.lastIndexOf(":")
    pending = new AbortController()
    const {signal} = pending
    try {
      const response = await fetch("/autocompletable/custom_emojis?" + new URLSearchParams({filter:match[1]}), {signal})
      if (!response.ok || response.redirected) return
      const doc = new DOMParser().parseFromString(await response.text(), "text/html")
      if (signal.aborted || !input.isConnected) return
      for (const prompt of doc.querySelectorAll("lexxy-prompt-item")) {
        const item = document.createElement("li")
        item.className = "lexxy-prompt-menu__item"
        item.id = menu.id + "-option-" + menu.childElementCount
        item.setAttribute("role", "option")
        item.dataset.text = prompt.querySelector("template[type=text]").content.textContent.trim()
        item.append(prompt.querySelector("template[type=menu]").content)
        item.onmousedown = event => { event.preventDefault(); insert(item) }
        menu.append(item)
      }
      if (menu.firstElementChild) {
        menu.classList.add("lexxy-prompt-menu--visible")
        input.setAttribute("aria-expanded", "true")
        select(menu.firstElementChild)
      }
    } catch (err) {
      if (!signal.aborted) console.error("Emoji lookup failed", err)
    } finally {
      if (pending?.signal === signal) pending = null
    }
  })
  input.addEventListener("blur", close)
  input.addEventListener("keydown", event => {
    if (event.isComposing) return
    if (event.key === "Escape") {
      if (selected || pending && !pending.signal.aborted) close()
      else input.form.querySelector("a").click()
    } else if (!selected) return
    else if (event.key === "ArrowDown") select(selected.nextElementSibling || menu.firstElementChild)
    else if (event.key === "ArrowUp") select(selected.previousElementSibling || menu.lastElementChild)
    else if (event.key === "Enter" || event.key === "Tab") insert(selected)
    else return
    event.preventDefault()
    event.stopPropagation()
  })
})
