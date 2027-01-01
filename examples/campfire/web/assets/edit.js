import "./confirm.js"
import "./edit-keys.js"

const frame = document.querySelector("turbo-frame.message__body")
import("./editor.js").then(({edit}) => edit(frame), () => {})

// Save from here, so that the text is still on the page if no answer comes.
const form = frame.querySelector(".save-edit").form
const alert = frame.querySelector("[role=alert]")
form.addEventListener("submit", async event => {
  event.preventDefault()
  const body = new FormData(form)
  const at = document.activeElement
  frame.inert = true
  alert.textContent = ""
  const field = form.querySelector("textarea, lexxy-editor [contenteditable=true]")
  field.removeAttribute("aria-invalid")
  try {
    const response = await fetch(form.action, {method:"POST", body, headers:{Accept:"text/html"}})
    const signedOut = response.redirected && new URL(response.url).pathname === "/session/new"
    if (response.ok && !signedOut) return location.assign(response.url)
    if (response.status === 422) field.setAttribute("aria-invalid", "true")
    alert.textContent = response.status === 422 ? "Enter a valid message."
      : response.status < 500 ? "This was not saved. You may have been signed out. Copy what you need, then reload the page."
      : "Could not confirm that this was saved. Try again."
  } catch {
    alert.textContent = "Could not confirm that this was saved. Check your connection, then try again."
  }
  frame.inert = false
  if (document.activeElement === document.body) at.focus({preventScroll:true})
})
