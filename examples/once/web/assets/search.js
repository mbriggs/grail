import "./confirm.js"
import "./message.js"

const results = document.querySelector("#search-results")
results.scrollTop = results.scrollHeight
// HTML maxlength counts UTF-16 code units. The server limits UTF-8 bytes.
const field = document.querySelector(".search-input input")
const encoder = new TextEncoder()
field.addEventListener("input", () => {
  const limit = Number(field.dataset.limit)
  field.setCustomValidity(encoder.encode(field.value).length > limit ?
    `Search queries can be at most ${limit} bytes.` : "")
})
const clear = document.querySelector(".search-input a")
clear.closest("form").addEventListener("keydown", event => {
  if (event.isComposing) return
  if (event.key === "Escape" || (event.target === clear && event.key === " ")) {
    event.preventDefault()
    clear.click()
  }
})
