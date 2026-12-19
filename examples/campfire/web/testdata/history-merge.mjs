import assert from "node:assert/strict"
import {launchMedia} from "../../testdata/browser.mjs"

const browser = await launchMedia()
try {
  const page = await browser.newPage()
  await page.goto(process.argv[2]+"/session/new")
  const cases = await page.evaluate(async () => {
    const {remember, draftSelector, mergeHistory} = await import("/assets/message_snapshots.js")
    const timeline = document.createElement("section")
    const template = document.createElement("template")
    template.innerHTML = '<article><div class="message__body"><p></p></div><div class="boosts"></div></article>'
    function card(id, text, boosts) {
      const post = template.content.firstChild.cloneNode(true)
      post.id = "message_"+id
      post.querySelector("p").textContent = text
      post.querySelector(".boosts").textContent = boosts
      return remember(post)
    }

    // Each of four posts has an independent local and remote state.
    const local = ["absent", "shown", "editing", "boosting"]
    const remote = ["absent", "original", "edited"]
    const radix = local.length * remote.length
    let checked = 0
    for (let state=0; state<radix**4; state++) {
      timeline.replaceChildren()
      const history = [], expected = []
      for (let i=0; i<4; i++) {
        const digit = Math.floor(state / radix**i) % radix
        const before = local[digit % local.length]
        const after = remote[Math.floor(digit / local.length)]
        const post = before === "absent" ? null : card(i, "original", "old")
        if (post) {
          timeline.append(post)
          // Player setup and localization happen after remembering server HTML.
          post.querySelector("p").dataset.mounted = "true"
          if (before === "editing") {
            post.querySelector("p").className = "message__body-content--editing"
            post.querySelector("p").textContent = "draft"
          }
          if (before === "boosting") post.append(Object.assign(document.createElement("input"), {className:"boost-draft"}))
        }
        if (after === "absent") continue
        history.push(card(i, after, "new"))
        expected.push({
          id:"message_"+i, text:before === "editing" ? "draft" : after,
          mounted:post && (before === "editing" || after === "original") ? post.querySelector("p") : null,
          boost:post?.querySelector("input") ?? null
        })
      }
      const drafts = [...timeline.children].filter(post => post.querySelector(draftSelector))
      mergeHistory(timeline, history, drafts)
      if (timeline.childElementCount !== expected.length) throw Error("Wrong count in state "+state)
      for (const [i,want] of expected.entries()) {
        const post = timeline.children[i]
        const body = post.querySelector("p")
        if (post !== history[i] || post.id !== want.id || body.textContent !== want.text ||
            (want.mounted && body !== want.mounted) || post.querySelector("input") !== want.boost ||
            post.querySelector(".boosts").textContent !== "new") {
          throw Error("Wrong post "+i+" in state "+state+": "+post.outerHTML)
        }
      }
      checked++
    }
    return checked
  })
  assert.equal(cases,20736)
} finally {
  await browser.close()
}
