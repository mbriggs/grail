import highlight from "./syntax.js"
import "./search.js"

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

// Let a narrow paragraph break at a directory boundary before it splits
// a filename. A word break adds no characters to a copied path.
for (const code of document.querySelectorAll("article :not(pre) > code")) {
  const path = code.textContent
  if (!/^[\w./-]+$/.test(path)) continue
  const parts = path.split(/(?<=\/)(?=[\w.])/)
  if (parts.length === 1) continue
  code.replaceChildren(parts[0])
  for (const part of parts.slice(1)) code.append(document.createElement("wbr"), part)
}

for (const code of document.querySelectorAll("pre code")) {
  const language = code.className.replace("language-", "")
  const grammar = highlight.getLanguage(language)
  if (grammar) highlight.highlightElement(code)
  const bar = document.createElement("div")
  bar.className = "codebar"
  bar.textContent = language === "html" ? "HTML" : grammar?.name || language || "Text"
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
// Make wide examples keyboard accessible before the first resize callback.
const blocks = document.querySelectorAll("pre")
blocks.forEach(allowScrolling)
document.fonts.ready.then(() => blocks.forEach(allowScrolling))
