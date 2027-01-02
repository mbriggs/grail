import highlight from "./syntax.js"
import "./search.js"

// Scroll only the sidebar. Leave keyboard navigation in the reader's hands.
function revealCurrent(nav) {
  const link = nav.querySelector("[aria-current]")
  if (!link || nav.matches(":focus-within")) return
  const top = link.offsetTop - nav.scrollTop
  if (top < 0 || top + link.offsetHeight > nav.clientHeight) {
    nav.scrollTop = link.offsetTop - nav.clientHeight / 2
  }
}
const sidebars = new ResizeObserver(entries => {
  for (const entry of entries) revealCurrent(entry.target)
})
for (const nav of document.querySelectorAll(".chapters, aside")) sidebars.observe(nav)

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
  // Together, so that the bar is as wide as the code needs.
  const frame = document.createElement("div")
  frame.className = "code"
  block.before(frame)
  frame.append(bar, block)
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

// Both tables of contents point to the same headings. Mark the section
// being read without changing focus, the address bar or browser history.
const headings = [...document.querySelectorAll(".reader article h2[id]")]
if (headings.length) {
  const links = document.querySelectorAll("aside nav a, article .contents nav a")
  let marked
  function markSection() {
    let heading = headings.findLast(h => h.getBoundingClientRect().top <= 100)
    // The last section may be too short to reach the top of the window.
    if (scrollY > 0 && scrollY + innerHeight >= document.documentElement.scrollHeight - 1) {
      heading = headings.find(h => "#" + h.id === location.hash && h.getBoundingClientRect().top >= 0) || headings.at(-1)
    }
    if (heading === marked) return
    marked = heading
    for (const link of links) {
      if (heading && link.hash === "#" + heading.id) link.setAttribute("aria-current", "location")
      else link.removeAttribute("aria-current")
    }
    revealCurrent(document.querySelector("aside"))
  }
  addEventListener("scroll", markSection, {passive:true})
  addEventListener("hashchange", markSection)
  new ResizeObserver(markSection).observe(document.querySelector(".reader article"))
  markSection()
}
