import assert from "node:assert/strict"
import {browser, errors, sharedRoom} from "./browser.mjs"

try {
  const {ada, bea} = await sharedRoom()
  await bea.bringToFront()
  await bea.evaluate(() => {
    window.held = []
    window.holdCard = 'id="message-1"'
  })

  const client = 'note " data-extra="yes & <tag>'
  const literal = '</template></turbo-stream><aside data-extra="yes">A & B</aside>'
  for (const action of ["append", "replace"]) {
    const edit = action === "replace"
    const fields = {"message[client_message_id]": client, "message[body]": literal}
    if (edit) {
      fields._method = "PATCH"
      fields["message[format]"] = "html"
      fields["message[body]"] = '<strong>Edited &amp; &lt;tag&gt;</strong><em> &lt;/template&gt;</em>'
    }
    await ada.evaluate(async fields => {
      await fetch("/rooms/1/messages" + (fields._method ? "/1" : ""), {
        method: "POST", redirect: "manual",
        headers: {"X-CSRF-Token": document.head.querySelector('meta[name="csrf-token"]').content},
        body: new URLSearchParams(fields)
      })
    }, fields)

    // Apply the real cable payload while the timeline is idle. A refresh
    // fallback could otherwise make a broken template replacement pass.
    await bea.waitForFunction(() => held.length && !running && !document.hidden)
    const applied = await bea.evaluate(() => {
      const html = JSON.parse(held.shift()).message
      const prior = document.querySelector("#message-1")
      return {html, patched: patchTimeline(html), detached: prior ? !prior.isConnected : null}
    })
    assert.ok(applied.html.startsWith(`<turbo-stream action="${action}"`))
    assert.equal(applied.patched, true)
    assert.equal(applied.detached, edit ? true : null)

    // Compare the live template insertion with two independent document
    // parses of the non-owner's cacheable card, including the edited version.
    const cards = await bea.evaluate(async () => {
      function inspect(doc) {
        const nodes = doc.querySelectorAll("#timeline > article")
        const card = nodes[0]
        const prose = card.querySelector(".prose")
        return {
          count: nodes.length, client: card.dataset.clientMessageId,
          extra: doc.querySelectorAll("[data-extra]").length,
          text: prose.textContent, tags: Array.from(prose.querySelectorAll("*"), node => node.localName),
          privateControls: card.querySelectorAll('a[href$="/edit"], input, meta').length
        }
      }
      const results = [inspect(document)]
      for (let i = 0; i < 2; i++) {
        const response = await fetch("/rooms/1", {cache: "no-store"})
        if (response.status !== 200) throw Error(response.status)
        results.push(inspect(new DOMParser().parseFromString(await response.text(), "text/html")))
      }
      return results
    })
    for (const card of cards) assert.deepEqual(card, {
      count: 1, client, extra: 0, text: edit ? "Edited & <tag> </template>" : literal,
      tags: edit ? ["strong", "em"] : ["p"], privateControls: 0
    })
  }
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
