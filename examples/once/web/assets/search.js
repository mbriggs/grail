import "./message.js"

const results = document.querySelector("#search-results")
results.scrollTop = results.scrollHeight
document.querySelector("#recent form")?.addEventListener("submit", event => {
  if (!confirm("Are you sure you want to clear your recent searches?")) event.preventDefault()
})
const field = document.querySelector("input[role=searchbox]")
field.form.addEventListener("reset", () => {
  if (field.defaultValue) location.assign("/searches")
  else field.focus()
})
field.addEventListener("keydown", event => {
  if (event.key === "Escape" && !event.isComposing) field.form.reset()
})
