// One active request and one highlighted option per field. Abort on blur,
// dismissal or new input, even while the response body is being decoded.
export function combobox(input, suggestions, choose, cancel) {
  const menu = input.form.querySelector("[role=listbox]")
  const status = input.form.querySelector("[data-lookup-error]")
  const prompt = menu.classList.contains("lexxy-prompt-menu")
  let pending, selected, caret

  // Emoji choices replace a range ending at the caret. People searches
  // use the whole field and stay valid when the selection changes.
  function moved() {
    return prompt && (input.selectionStart !== caret || input.selectionEnd !== caret)
  }
  if (prompt) input.addEventListener("selectionchange", () => {
    if (moved()) close()
  })

  function close() {
    pending?.abort()
    menu.replaceChildren()
    if (prompt) menu.classList.remove("lexxy-prompt-menu--visible")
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
    close()
    if (!moved()) choose(item.choice)
    input.focus()
  }

  // A touch user can type a complete emoji prefix before the form arrives.
  input.addEventListener("input", lookup)
  // WebKit restores the selection after focusin, before focus() returns.
  if (prompt && input.value) queueMicrotask(() => {
    if (!pending && document.activeElement === input && input.selectionStart === input.selectionEnd) lookup()
  })

  async function lookup() {
    close()
    caret = input.selectionStart
    if (status) status.textContent = ""
    pending = new AbortController()
    const {signal} = pending
    try {
      const choices = await suggestions(signal)
      if (signal.aborted || !input.isConnected || !choices) return
      for (const choice of choices) {
        const item = document.createElement("li")
        if (prompt) item.className = "lexxy-prompt-menu__item"
        item.id = menu.id + "-option-" + menu.childElementCount
        item.setAttribute("role", "option")
        item.choice = choice
        item.append(choice.label)
        item.onmousedown = event => { event.preventDefault(); insert(item) }
        menu.append(item)
      }
      if (menu.firstElementChild) {
        if (prompt) {
          menu.classList.add("lexxy-prompt-menu--visible")
          placePrompt(menu)
        }
        input.setAttribute("aria-expanded", "true")
        select(menu.firstElementChild)
      }
    } catch (err) {
      if (signal.aborted || !input.isConnected) return
      if (status) status.textContent = status.dataset.lookupError
      else console.error("Suggestion lookup failed", err)
    } finally {
      if (pending?.signal === signal) pending = null
    }
  }
  input.addEventListener("blur", close)
  input.addEventListener("keydown", event => {
    if (event.isComposing) return
    if (moved()) close()
    if (event.key === "Escape") {
      if (selected || pending && !pending.signal.aborted) close()
      else cancel?.()
    } else if (!selected) return
    else if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      const down = event.key === "ArrowDown"
      const next = down ? selected.nextElementSibling : selected.previousElementSibling
      if (next) select(next)
      else if (!prompt) select(down ? menu.firstElementChild : menu.lastElementChild)
    } else if (event.key === "Enter" || event.key === "Tab") insert(selected)
    else return
    event.preventDefault()
    event.stopPropagation()
  })
}

export function placePrompt(menu) {
  menu.removeAttribute("data-above")
  const results = menu.closest("#search-results")
  const bottom = results?.getBoundingClientRect().bottom ??
    document.querySelector("#composer")?.getBoundingClientRect().top ?? innerHeight
  menu.toggleAttribute("data-above", menu.getBoundingClientRect().bottom > Math.min(bottom, visualViewport.height))
}
