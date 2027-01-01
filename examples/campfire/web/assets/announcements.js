// Tell a screen reader about messages from other people. The timeline itself can't be a live
// region, because history and reconnects would be read aloud too.
export function announcer(region, signal) {
  const pause = 1000, most = 3
  let arrivals = []
  let missed = false
  let timer
  signal.addEventListener("abort", () => clearTimeout(timer))

  function say(...lines) {
    region.replaceChildren(...lines.map(text => {
      const line = document.createElement("p")
      line.dir = "auto"
      line.textContent = text
      return line
    }))
  }

  function flush() {
    timer = null
    // A message may have been edited or deleted during the pause, or have its editor open.
    const waiting = arrivals
    arrivals = []
    const lines = waiting.map(article => document.getElementById(article.id))
      .filter(article => article?.querySelector("message-content")).map(describe)
    if (!lines.length) return
    // Reading out a burst would hold up whatever the reader does next.
    if (lines.length > most) say(`${lines.length} new messages`)
    else say(...lines)
  }

  return {
    arrived(article) {
      arrivals.push(article)
      timer ??= setTimeout(flush, pause)
    },
    // The reader is further up in the history, where the message doesn't show.
    elsewhere() {
      if (missed) return
      missed = true
      say("New messages. Use Jump to latest to read them.")
    },
    caughtUp() { missed = false },
    // An edited or deleted message shouldn't stay here as it was.
    clear() { region.replaceChildren() }
  }
}

function describe(article) {
  const author = article.querySelector(".message__author").textContent
  const content = article.querySelector("message-content").cloneNode(true)
  const file = content.querySelector("a.message-file")
  const sound = content.querySelector("message-sound button")
  for (const image of content.querySelectorAll("img[alt]")) image.replaceWith(image.alt)
  const text = file ? "sent " + file.download
    : sound ? sound.getAttribute("aria-label").replace(/^Play /, "played ")
    : content.textContent.replace(/\s+/g, " ").trim()
  const limit = 300
  return `${author}: ${text.length > limit ? text.slice(0, limit) + "…" : text}`
}
