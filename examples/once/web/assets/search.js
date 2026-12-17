import "./message.js"

const results = document.querySelector("#search-results")
const clock = new Intl.DateTimeFormat(undefined,{hour:"numeric",minute:"2-digit"})
for (const post of results.children) {
  const stamp = post.querySelector("time[data-ms]")
  const sent = new Date(Number(stamp.dataset.ms))
  stamp.dateTime = sent.toISOString()
  stamp.title = sent.toLocaleString()
  stamp.textContent = clock.format(sent)
  post.classList.toggle("message--me", post.dataset.creator === results.dataset.viewer)
}
results.scrollTop = results.scrollHeight
document.querySelector("#recent form")?.addEventListener("submit", event => {
  if (!confirm("Are you sure you want to clear your recent searches?")) event.preventDefault()
})
document.querySelector("input[role=searchbox]").addEventListener("keydown", event => {
  if (event.key === "Escape") location.assign("/searches")
})
