// One prompt follows the focused field, including dynamically created boosts.
{
  const menu = document.createElement("ul")
  menu.id = "emoji-options"
  menu.role = "listbox"
  menu.hidden = true
  document.body.append(menu)
  let active

  function close() {
    if (!active) return
    active.request.abort()
    active.field.ariaExpanded = "false"
    active.field.removeAttribute("aria-activedescendant")
    menu.hidden = true
    menu.replaceChildren()
    active = null
  }

  function trigger(field) {
    let node, text, end
    if (field.isContentEditable) {
      const selection = getSelection()
      node = selection.anchorNode
      if (!selection.isCollapsed || node?.nodeType !== Node.TEXT_NODE || !field.contains(node)) return
      if (node.parentElement.closest("code, pre, action-text-attachment")) return
      text = node.data
      end = selection.anchorOffset
    } else {
      if (field.selectionStart !== field.selectionEnd) return
      text = field.value
      end = field.selectionStart
    }
    const query = text.slice(0, end).match(/(?:^|\s):([a-zA-Z0-9_+-]{0,14})$/)
    if (query) return {node, end, filter: query[1]}
    if (!node) return
    const mention = text.slice(0, end).match(/(?:^|\s)@([^\s@]*)$/u)
    const room = field.closest(".editor").dataset.room
    if (mention && room) return {node, end, filter: mention[1], room}
  }

  function select(item) {
    if (!item) return
    menu.querySelector("[aria-selected]")?.removeAttribute("aria-selected")
    item.ariaSelected = "true"
    active.field.setAttribute("aria-activedescendant", item.id)
    item.scrollIntoView({block: "nearest"})
  }

  function pick(item) {
    const {field, node, end, filter, room} = active
    const current = trigger(field)
    if (!current || current.node !== node || current.end !== end || current.filter !== filter || current.room !== room) return close()
    const start = end - filter.length - 1
    const code = item.textContent
    close()
    if (node) {
      // Keep actual text for plain drafts, quoting and validation. Only
      // the editor shows a thumbnail in place of the typed shortcode.
      const token = document.createElement("action-text-attachment")
      const id = room ? item.dataset.mention : item.dataset.sgid
      if (!id) return
      token.setAttribute("sgid", id)
      token.contentEditable = "false"
      if (room) {
        token.textContent = "@" + code
      } else {
        token.className = "emoji-token"
        token.append(item.querySelector("img"), code)
      }
      getSelection().setBaseAndExtent(node, start, node, end)
      document.execCommand("insertHTML", false, token.outerHTML)
      // Chromium can leave the caret inside the non-editable label.
      const selection = getSelection()
      const slot = selection.anchorNode?.parentElement?.closest("action-text-attachment")
      if (slot) selection.getRangeAt(0).setStartAfter(slot)
    } else {
      field.setRangeText(code, start, end, "end")
      field.dispatchEvent(new Event("input", {bubbles: true}))
    }
  }

  document.addEventListener("input", async event => {
    close()
    const field = event.target
    if (event.isComposing || !field.matches(".editor .editable, .boost-form input")) return
    const match = trigger(field)
    if (!match) return
    const request = new AbortController()
    active = {...match, field, request}
    try {
      const url = new URL(match.room ? "/autocompletable/users" : "/autocompletable/custom_emojis", location.origin)
      if (match.room) url.searchParams.set("room_id", match.room)
      url.searchParams.set("filter", match.filter)
      const response = await fetch(url, {signal: request.signal})
      if (!response.ok || response.redirected) throw new Error()
      const fragment = document.createElement("template")
      fragment.innerHTML = await response.text()
      if (request.signal.aborted) return
      const items = fragment.content.querySelectorAll("li[role=option]")
      if (!items.length || field !== document.activeElement) return close()
      menu.ariaLabel = match.room ? "People" : "Custom emoji"
      menu.replaceChildren(...items)
      field.setAttribute("aria-controls", menu.id)
      field.ariaExpanded = "true"
      menu.hidden = false
      const box = field.getBoundingClientRect()
      menu.style.left = Math.max(0, Math.min(box.left, innerWidth - menu.offsetWidth)) + "px"
      menu.style.top = (box.bottom + menu.offsetHeight <= innerHeight ? box.bottom : Math.max(0, box.top - menu.offsetHeight)) + "px"
      select(menu.firstElementChild)
    } catch {
      // A missing suggestion service must leave normal typing available.
      if (!request.signal.aborted) close()
    }
  })

  menu.onmousedown = event => {
    const item = event.target.closest("li")
    if (item) {
      event.preventDefault()
      pick(item)
    }
  }
  document.addEventListener("focusout", event => {
    if (event.target === active?.field) close()
  })
  document.addEventListener("pointerdown", event => {
    if (!menu.contains(event.target)) close()
  })
  document.addEventListener("keydown", event => {
    if (event.target !== active?.field || event.isComposing) return
    const item = menu.querySelector("[aria-selected]")
    if (!item || !["ArrowDown", "ArrowUp", "Enter", "Tab", "Escape"].includes(event.key)) {
      if (event.key !== "Shift") close()
      return
    }
    event.preventDefault()
    event.stopPropagation()
    switch (event.key) {
      case "ArrowDown": select(item.nextElementSibling); break
      case "ArrowUp": select(item.previousElementSibling); break
      case "Escape": close(); break
      default: pick(item)
    }
  }, true)
}
