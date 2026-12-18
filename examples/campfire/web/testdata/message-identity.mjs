import {messageAction, post, readers} from "./actions.mjs"
import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, ada, pat] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const {page:reader, other:peer} = await readers(browser,url,ada,pat)
  const field = reader.locator("#composer [contenteditable=true]")
  await field.pressSequentially("Original")
  await field.press("Enter")
  const original = reader.locator("article").filter({hasText:"Original"})
  const clientID = await original.getAttribute("data-client-message-id")
  assert.ok(clientID)
  const originalID = await original.getAttribute("data-message-id")

  // Once permits duplicate client IDs. Only persisted keys may address
  // an edit, both on the editing page and over the reader's live stream.
  for (const id of ["distinct", clientID]) {
    const text = id === clientID ? "Reused" : "Control"
    const status = await post(peer, text, id)
    assert.equal(status,200)
    const card = peer.locator("article").filter({hasText:text})
    const key = await card.getAttribute("data-message-id")
    assert.notEqual(key,originalID)
    const received = reader.locator("#message_"+key)
    assert.equal(await received.getAttribute("data-client-message-id"),id)
    await messageAction(card, "Edit message")
    const editor = peer.locator("article lexxy-editor [contenteditable=true]")
    await editor.filter({hasText:text}).waitFor()
    await editor.press("End")
    await editor.pressSequentially(" edited")
    await editor.press("Control+Enter")
    for (const page of [reader,peer]) {
      await page.locator("message-content").filter({hasText:text+" edited"}).waitFor()
      assert.equal(await page.locator("#presentation_message_"+originalID).textContent(),"Original")
      assert.equal(await page.locator("#presentation_message_"+key).textContent(),text+" edited")
    }
  }

  // Compare the Cable append and replacement with freshly parsed server
  // HTML. Keep JavaScript from repairing a stale response on the second tab.
  const snapshot = await reader.context().newPage()
  await snapshot.route("**/*", route => route.request().isNavigationRequest() ? route.continue() : route.abort())
  const guide = 'Guide "A & B" <draft>'
  const body = version => `<strong>${version} A &amp; B</strong> <em>&lt;section&gt;</em>`
  const reads = []
  reader.on("request", request => {
    if (new URL(request.url()).pathname.startsWith("/rooms/1")) reads.push(request.url())
  })
  await post(peer,body("First"),guide)
  const key = await reader.locator("article").filter({hasText:"First A & B"}).getAttribute("data-message-id")
  const path = url+"/rooms/1/messages/"+key
  for (const version of ["First","Revised"]) {
    if (version === "Revised") {
      const token = await peer.locator("form:has(#composer) [name=authenticity_token]").inputValue()
      const response = await peer.request.patch(path, {
        headers:{"X-CSRF-Token":token, Accept:"text/vnd.turbo-stream.html"}, form:{"message[body]":body(version)}
      })
      assert.equal(response.status(),200)
    }
    for (const destination of [null,path,url+"/rooms/1"]) {
      if (destination) await snapshot.goto(destination)
      const card = (destination ? snapshot : reader).locator("#message_"+key)
      await card.locator("message-content strong").filter({hasText:version}).waitFor()
      assert.equal(await card.getAttribute("data-client-message-id"),guide)
      assert.equal(await card.locator("message-content").textContent(),version+" A & B <section>")
      assert.equal(await card.locator("message-content em").textContent(),"<section>")
    }
  }
  assert.deepEqual(reads,[])
} finally {
  await browser.close()
}
