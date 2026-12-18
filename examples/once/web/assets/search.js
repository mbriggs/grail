import "./confirm.js"
import "./message.js"

const results = document.querySelector("#search-results")
results.scrollTop = results.scrollHeight
const field = document.querySelector("input[role=searchbox]")
field.form.addEventListener("reset", () => {
  if (field.defaultValue) location.assign("/searches")
  else field.focus()
})
field.addEventListener("keydown", event => {
  if (event.key === "Escape" && !event.isComposing) field.form.reset()
})
