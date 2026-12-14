// Shared message cards contain neither session tokens nor delete controls.
customElements.define("campfire-boost", class extends HTMLElement {
  connectedCallback() {
    if (this.dataset.booster !== document.querySelector("#typing").dataset.user) return
    const text = this.querySelector("span")
    if (!text) return
    const toggle = document.createElement("button")
    toggle.textContent = text.textContent
    toggle.ariaExpanded = "false"
    const remove = document.createElement("button")
    remove.textContent = "Delete this boost"
    remove.hidden = true
    toggle.onclick = () => {
      remove.hidden = !remove.hidden
      toggle.ariaExpanded = String(!remove.hidden)
    }
    remove.onclick = () => sendBoost(this, null)
    text.replaceWith(toggle, remove)
  }
})

conversation.addEventListener("click", event => {
  const button = event.target.closest(".quick-boosts button, .new-boost")
  if (!button) return
  button.closest("details").open = false
  if (!button.matches(".new-boost")) {
    sendBoost(button, button.textContent)
    return
  }
  const card = button.closest("article")
  let form = card.querySelector(".boost-form")
  if (!form) {
    form = document.querySelector("#boost-form").content.firstElementChild.cloneNode(true)
    card.append(form)
    const input = form.querySelector("input")
    form.onsubmit = event => {
      event.preventDefault()
      if (input.value.trim()) sendBoost(form, input.value)
    }
    form.querySelector("[type=button]").onclick = () => form.remove()
    input.onkeydown = event => {
      if (event.key === "Escape") form.remove()
    }
  }
  form.querySelector("input").focus()
})

async function sendBoost(control, content) {
  if (control.inert) return
  const card = control.closest("article")
  let path = composer.action + "/" + card.id.slice(8) + "/boosts"
  const body = new URLSearchParams({authenticity_token: composer.querySelector("[name=authenticity_token]").value})
  if (content === null) {
    path += "/" + control.dataset.id
    body.set("_method", "DELETE")
  } else {
    body.set("boost[content]", content)
  }
  control.inert = true
  try {
    const response = await fetch(path, {method: "POST", body, redirect: "error"})
    if (response.status !== 204) throw Error("Boost failed")
    if (control.matches("form")) control.remove()
    if (conversation.dataset.live !== "true") refresh()
  } catch {
    window.alert("Could not confirm your boost. Check the message before retrying.")
  } finally {
    control.inert = false
  }
}
