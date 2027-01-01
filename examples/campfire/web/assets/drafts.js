// Save these forms from here, so the page and what was typed stay when no answer comes.
const forms = "form[data-keep-draft]"
const unsure = "Could not confirm that this was saved. Check your connection, then try again."
const limited = "This was not saved. Wait a few minutes, then try again."
const refused = "This was not saved. You may have been signed out. Copy what you need, then reload the page."

document.addEventListener("submit", async event => {
  const form = event.target
  if (!form.matches(forms)) return
  event.preventDefault()
  const fields = new URLSearchParams(new FormData(form, event.submitter))
  // Nothing typed from here on would be part of this save.
  const at = document.activeElement
  form.inert = true
  form.querySelector(":scope > [role=alert]")?.remove()
  try {
    // The server answers this header with the address instead of a redirect. Following one
    // from here would use up the message for the next page.
    const response = await fetch(form.action, {
      method:"POST", body:fields, headers:{"X-Keep-Draft":"1"}
    })
    const next = response.headers.get("X-Location")
    if (next && new URL(next, location.href).pathname !== "/session/new") return location.assign(next)
    if ([409, 422, 429].includes(response.status)) {
      if (redisplay(form, await response.text())) return
      warn(form, limited)
    } else warn(form, response.status < 500 ? refused : unsure)
  } catch {
    // The change may have been saved before the answer was lost, so never send it again unasked.
    warn(form, unsure)
  }
  form.inert = false
  if (document.activeElement === document.body) at.focus({preventScroll:true})
})

// The server sends the whole page again. Take its form and its message.
function redisplay(form, html) {
  const page = new DOMParser().parseFromString(html, "text/html")
  const next = page.querySelector(forms)
  if (!next) return false // A limit on the whole address answers without a page.
  const message = [...page.querySelectorAll("[role=alert]")].map(alert => alert.textContent.trim()).find(Boolean)
  form.replaceWith(document.adoptNode(next))
  next.querySelector("[autofocus]")?.focus()
  warn(next, message)
  return true
}

function warn(form, text) {
  const message = document.createElement("p")
  message.role = "alert"
  message.className = "txt-negative txt-align-center"
  message.textContent = text
  form.append(message)
}
