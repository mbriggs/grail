import "./message.js"

const results = document.querySelector("#search-results")
results.scrollTop = results.scrollHeight
document.querySelector("#recent form")?.addEventListener("submit", event => {
  if (!confirm("Are you sure you want to clear your recent searches?")) event.preventDefault()
})
document.querySelector("input[role=searchbox]").addEventListener("keydown", event => {
  if (event.key === "Escape") location.assign("/searches")
})
