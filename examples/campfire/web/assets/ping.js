import {combobox} from "./combobox.js"

function portrait(user) {
  const image = new Image(24,24)
  image.alt = ""
  image.src = user.avatar_url
  return image
}

customElements.define("ping-people", class extends HTMLElement {
  connectedCallback() {
    if (this.ready) return
    this.ready = true
    const input = this.querySelector("input[role=combobox]")
    const selections = this.querySelector("[data-selections]")
    const submit = this.querySelector("button[disabled]")
    const selected = new Set([this.dataset.viewer])
    this.hidden = false
    const cancel = input.form.querySelector("[data-cancel]")
    const start = document.getElementById("new-ping")
    if (start) cancel.onclick = event => {
      event.preventDefault()
      const frame = this.closest("turbo-frame")
      frame.removeAttribute("src")
      frame.replaceChildren()
      start.focus()
    }
    input.focus()

    combobox(input, async signal => {
      const term = input.value.trim().toLowerCase()
      if (!term) return
      const query = new URLSearchParams({query:input.value})
      const response = await fetch("/autocompletable/users?" + query, {signal, headers:{Accept:"application/json"}})
      if (!response.ok || response.redirected) throw new Error("People search failed")
      const people = await response.json()
      // Enter picks the first result. Prefer a name prefix, then a later
      // word, while keeping substring matches available for selection.
      function rank(user) {
        const name = user.name.toLowerCase()
        if (name.startsWith(term)) return 0
        return name.replace(/\s/g, " ").includes(" " + term) ? 1 : 2
      }
      people.sort((a,b) => rank(a) - rank(b) || a.name.localeCompare(b.name))
      return people.filter(user => !selected.has(String(user.value))).map(user => {
        const label = document.createElement("span")
        label.append(portrait(user), " ", user.name)
        return {label,user}
      })
    }, ({user,label}) => {
      const id = String(user.value)
      const chip = document.createElement("button")
      chip.type = "button"
      chip.setAttribute("aria-label", "Remove " + user.name)
      const field = document.createElement("input")
      field.type = "hidden"
      field.name = "user_ids[]"
      field.value = id
      chip.append(label, " ×")
      chip.onclick = () => {
        selected.delete(id)
        field.remove()
        chip.remove()
        submit.disabled = !selections.childElementCount
        input.focus()
      }
      selections.append(chip)
      this.append(field)
      selected.add(id)
      submit.disabled = false
      input.value = ""
    }, () => cancel.click())
    input.onkeydown = event => {
      if (event.key === "Backspace" && !event.isComposing && !input.value) selections.lastElementChild?.click()
    }
  }
})
