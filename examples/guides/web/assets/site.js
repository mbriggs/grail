import highlight from "./highlight.min.js"

const theme = document.querySelector("#theme")
const system = matchMedia("(prefers-color-scheme: dark)")
function setTheme(dark) {
  document.documentElement.dataset.theme = dark ? "dark" : "light"
  theme.setAttribute("aria-pressed", String(dark))
}
theme.hidden = false
let preference
try { preference = localStorage.getItem("grail-theme") } catch {}
setTheme(preference ? preference === "dark" : system.matches)
theme.onclick = () => {
  setTheme(theme.getAttribute("aria-pressed") !== "true")
  preference = document.documentElement.dataset.theme
  try { localStorage.setItem("grail-theme", preference) } catch {}
}
system.onchange = () => { if (!preference) setTheme(system.matches) }

const search = document.querySelector("#search")
const dialog = document.querySelector("dialog")
const query = dialog.querySelector("input")
const results = dialog.querySelector("nav")
const status = dialog.querySelector("[role=status]")
let index
search.hidden = false
search.onclick = async () => {
  dialog.showModal()
  query.select()
  if (index) return
  status.textContent = "Loading guides…"
  try {
    const response = await fetch("/search.json")
    if (!response.ok) throw new Error()
    index = await response.json()
    query.oninput()
  } catch {
    status.textContent = "Could not load search. Close and reopen to retry."
  }
}
document.addEventListener("keydown", event => {
  if (event.key === "/" && !dialog.open && !event.metaKey && !event.ctrlKey && !event.altKey) {
    event.preventDefault()
    search.click()
  }
})
query.oninput = () => {
  if (!index) return
  const value = query.value.toLowerCase().trim()
  const terms = value.split(/\s+/)
  const matches = []
  for (const row of index) {
    const title = row.Title.toLowerCase()
    const [slug,section] = row.URL.slice("/guides/".length).split("#")
    if (!value && section) continue
    const name = slug.replaceAll("-", " ")
    const text = title+" "+name+" "+row.Text.toLowerCase()
    if (!terms.every(term => text.includes(term))) continue
    let rank = 0
    if (title === value || (!section && name === value)) rank = 3
    else if (title.includes(value)) rank = 2
    else if (terms.every(term => title.includes(term))) rank = 1
    matches.push({row,rank})
  }
  // Preserve the reading order for equally relevant results.
  matches.sort((a,b) => b.rank-a.rank)
  results.replaceChildren(...matches.map(({row}) => {
    const a = document.createElement("a")
    a.href = row.URL
    a.textContent = row.Title
    return a
  }))
  status.textContent = matches.length ? matches.length + (matches.length === 1 ? " match" : " matches") : "No matches. Try a shorter phrase."
}
query.onkeydown = event => {
  const first = results.firstElementChild
  if (event.key === "Enter") first?.click()
  if (event.key === "ArrowDown") {
    event.preventDefault()
    first?.focus()
  }
}
results.onkeydown = event => {
  if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return
  event.preventDefault()
  const link = event.target
  if (event.key === "ArrowDown") link.nextElementSibling?.focus()
  else (link.previousElementSibling || query).focus()
}
dialog.addEventListener("click", event => {
  if (event.target.closest("a")) dialog.close()
})
for (const heading of document.querySelectorAll("article :is(h2,h3)[id]")) {
  const anchor = document.createElement("a")
  anchor.href = "#" + heading.id
  anchor.textContent = "#"
  anchor.setAttribute("aria-label", "Link to " + heading.textContent)
  heading.append(anchor)
}
const current = document.querySelector(".chapters [aria-current]")
if (current) {
  const nav = current.parentElement
  if (current.offsetTop + current.offsetHeight > nav.clientHeight) {
    nav.scrollTop = current.offsetTop - nav.clientHeight / 2
  }
}
const narrow = matchMedia("(max-width: 760px)")
function allowScrolling(block) {
  if (block.scrollWidth > block.clientWidth) block.tabIndex = 0
  else block.removeAttribute("tabindex")
}
const sizes = new ResizeObserver(entries => {
  for (const entry of entries) allowScrolling(entry.target)
})
for (const code of document.querySelectorAll("pre code")) {
  const language = code.className.replace("language-", "")
  if (highlight.getLanguage(language)) highlight.highlightElement(code)
  const bar = document.createElement("div")
  bar.className = "codebar"
  bar.textContent = language || "Text"
  const block = code.parentNode
  block.before(bar)
  sizes.observe(block)
  const wrap = document.createElement("button")
  wrap.textContent = "Wrap"
  // CSS follows the viewport until the reader chooses a wrapping mode.
  const followWidth = () => wrap.setAttribute("aria-pressed", String(narrow.matches))
  followWidth()
  narrow.addEventListener("change", followWidth)
  wrap.onclick = () => {
    narrow.removeEventListener("change", followWidth)
    const enabled = getComputedStyle(code).whiteSpace === "pre"
    code.style.whiteSpace = enabled ? "pre-wrap" : "pre"
    wrap.setAttribute("aria-pressed", String(enabled))
    allowScrolling(block)
  }
  bar.append(wrap)
  if (!navigator.clipboard) continue
  const button = document.createElement("button")
  button.textContent = "Copy"
  button.setAttribute("aria-live", "polite")
  button.onclick = async () => {
    try {
      await navigator.clipboard.writeText(code.textContent)
      button.textContent = "Copied"
    } catch { button.textContent = "Select text to copy" }
    setTimeout(() => button.textContent = "Copy", 2300)
  }
  bar.append(button)
}
