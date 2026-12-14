{
  const field = document.querySelector("#ping_people")
  const menu = document.querySelector("#people-options")
  const recipients = document.querySelector("#recipients")
  const status = document.querySelector("#people-status")
  let timer, request

  function close() {
    clearTimeout(timer)
    request?.abort()
    menu.hidden = true
    menu.replaceChildren()
    field.ariaExpanded = "false"
    field.removeAttribute("aria-activedescendant")
    status.textContent = ""
  }

  function highlight(item) {
    if (!item) return
    menu.querySelector("[aria-selected]")?.removeAttribute("aria-selected")
    item.ariaSelected = "true"
    field.setAttribute("aria-activedescendant", item.id)
    item.scrollIntoView({block: "nearest"})
  }

  function choose(item) {
    const input = document.createElement("input")
    input.type = "hidden"
    input.name = "user_ids[]"
    input.value = item.dataset.userId
    const chip = document.createElement("button")
    chip.type = "button"
    chip.ariaLabel = "Remove " + item.textContent
    chip.append(input, ...item.childNodes, " ×")
    chip.onclick = () => {
      chip.remove()
      field.focus()
      search()
    }
    recipients.append(chip)
    field.value = ""
    field.setCustomValidity("")
    close()
    field.focus()
  }

  async function suggest(signal) {
    try {
      const response = await fetch("/autocompletable/users?filter=" + encodeURIComponent(field.value), {signal})
      if (!response.ok || response.redirected) throw new Error()
      const fragment = document.createElement("template")
      fragment.innerHTML = await response.text()
      if (signal.aborted || field !== document.activeElement) return
      const exclude = new Set([field.dataset.viewer, ...Array.from(recipients.querySelectorAll("input"), i => i.value)])
      for (const item of fragment.content.querySelectorAll("li[data-user-id]")) {
        if (!exclude.has(item.dataset.userId)) menu.append(item)
      }
      if (!menu.childElementCount) {
        status.textContent = "No other matches. Try a more specific name or use the full list."
        return
      }
      menu.hidden = false
      field.ariaExpanded = "true"
      highlight(menu.firstElementChild)
    } catch {
      if (!signal.aborted) status.textContent = "Search unavailable. Try the full list."
    }
  }

  function search() {
    close()
    field.setCustomValidity(field.value ? "Choose a person or clear the search." : "")
    if (!field.value.trim()) return
    request = new AbortController()
    timer = setTimeout(() => suggest(request.signal), 300)
  }

  field.parentElement.className = "field"
  field.parentElement.hidden = false
  field.focus()
  field.oninput = search
  field.onblur = close
  menu.onmousedown = event => event.preventDefault()
  menu.onclick = event => {
    const item = event.target.closest("li")
    if (item) choose(item)
  }
  field.onkeydown = event => {
    if (event.isComposing) return
    const item = menu.querySelector("[aria-selected]")
    if (event.key === "Backspace" && !field.value) recipients.lastElementChild?.remove()
    if (event.key === "Escape") close()
    if (!item || !["ArrowDown", "ArrowUp", "Enter"].includes(event.key)) return
    event.preventDefault()
    if (event.key === "Enter") choose(item)
    else highlight(event.key === "ArrowDown" ? item.nextElementSibling : item.previousElementSibling)
  }
}
