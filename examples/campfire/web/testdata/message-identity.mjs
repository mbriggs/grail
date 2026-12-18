import {messageAction, postWithClientID} from "./actions.mjs"
import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, ada, pat] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
async function join(token) {
  const context = await browser.newContext()
  context.setDefaultTimeout(5000)
  await context.addCookies([{url, name:"session_token", value:token}])
  const page = await context.newPage()
  await page.goto(url+"/rooms/1")
  await page.locator("[data-stream][data-connected]").waitFor({state:"attached"})
  return page
}

try {
  const [reader, peer] = await Promise.all([join(ada), join(pat)])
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
    const status = await postWithClientID(peer, text, id)
    assert.equal(status,200)
    const post = peer.locator("article").filter({hasText:text})
    const key = await post.getAttribute("data-message-id")
    assert.notEqual(key,originalID)
    const received = reader.locator("#message_"+key)
    assert.equal(await received.getAttribute("data-client-message-id"),id)
    await messageAction(post, "Edit message")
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
} finally {
  await browser.close()
}
