import "./confirm.js"
import "./message.js"

const results = document.querySelector("#search-results")
results.scrollTop = results.scrollHeight
const clear = document.querySelector(".search-input a")
clear.closest("form").addEventListener("keydown", event => {
  if (event.isComposing) return
  if (event.key === "Escape" || (event.target === clear && event.key === " ")) {
    event.preventDefault()
    clear.click()
  }
})
