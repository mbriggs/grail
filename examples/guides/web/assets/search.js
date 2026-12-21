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

function searchGuides(rows, query) {
  const value = query.trim().toLowerCase().replace(/\s+/g, " ").replace(/^github\.com\/mbriggs\/grail\//, "")
  if (!value) return rows.filter(row => !row.URL.includes("#")).map(row => ({row}))

  // Short package names work when unambiguous. Several paths end in /sqlite.
  const [name] = value.split(".")
  const named = pkg => pkg === name || pkg.endsWith("/"+name) ||
    (name === "pgtest" && pkg === "testdb/pg")
  const owners = rows.filter(row => row.Packages?.some(named))
  const owner = owners.length === 1 ? owners[0] : owners.find(row => row.Packages.includes(name))
  const phrase = owner && value.includes(".") ? value.split("/").at(-1) : value
  const terms = phrase.split(" ")
  // "SQL" should find checked queries before every mention of "SQLite".
  const word = /^[a-z0-9]+$/.test(phrase) && new RegExp("\\b"+phrase+"\\b")
  const whole = s => word ? word.test(s) : s.includes(phrase)
  const matches = []
  for (const row of rows) {
    if (row === owner && value === name) {
      matches.push({row, rank: 6, pkg: row.Packages.find(named)})
      continue
    }
    const [slug, section] = row.URL.slice("/guides/".length).split("#")
    const title = row.Title.toLowerCase()
    const heading = title.split(" / ").at(-1)
    const text = row.Text.toLowerCase()
    const topic = slug.replaceAll("-", " ")
    // Let the chapter narrow a search. Only list sections that contribute a match.
    if (section && !terms.some(term => heading.includes(term) || text.includes(term))) continue
    if (!terms.every(term => title.includes(term) || topic.includes(term) || text.includes(term))) continue

    let rank = 1
    if (heading === phrase || (!section && topic.startsWith(phrase))) rank = 5
    else if (whole(heading)) rank = 4
    else if (whole(text)) rank = 3
    else if (terms.every(term => heading.includes(term))) rank = 2
    if (owner && (row === owner || row.URL.startsWith(owner.URL+"#"))) rank += 0.5
    const needle = terms.find(term => !heading.includes(term) && text.includes(term))
    matches.push({row, rank, needle: needle && text.includes(phrase) ? phrase : needle})
  }
  // Preserve the reading order for ties.
  matches.sort((a,b) => b.rank-a.rank)
  // Fall back to partial words and scattered terms while the reader types.
  return matches[0]?.rank >= 3 ? matches.filter(match => match.rank >= 3) : matches
}

// Use text nodes even for source code. A match can contain literal HTML.
function excerpt(text, needle) {
  const at = text.toLowerCase().indexOf(needle)
  const end = at + needle.length
  const left = text.lastIndexOf(" ", Math.max(0, at - 32)) + 1
  const right = text.indexOf(" ", end + 48)
  const match = document.createElement("mark")
  match.textContent = text.slice(at, end)
  const after = right < 0 || right+16 > text.length ? text.slice(end) : text.slice(end, right)+"\u00a0…"
  return [left ? "…\u00a0" : "", text.slice(left, at), match, after]
}

function resultLink({row, pkg, needle}, i) {
  const a = document.createElement("a")
  a.href = row.URL
  const [chapter, section] = row.Title.split(" / ")
  if (section) {
    const label = document.createElement("span")
    label.textContent = chapter
    a.append(label, " ", section)
  } else a.textContent = chapter
  if (pkg || needle) {
    const detail = document.createElement("small")
    if (pkg) detail.textContent = pkg
    else detail.append(...excerpt(row.Text, needle))
    detail.id = "excerpt-"+i
    a.setAttribute("aria-label", a.textContent)
    a.setAttribute("aria-describedby", detail.id)
    a.append(detail)
  }
  return a
}

query.oninput = () => {
  if (!index) return
  const matches = searchGuides(index, query.value)
  results.replaceChildren(...matches.map(resultLink))
  results.scrollTop = 0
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
