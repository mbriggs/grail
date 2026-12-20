import {deleteFrom, messageAction} from "./actions.mjs"
import {openEditor} from "./editor.mjs"
import assert from "node:assert/strict"
import {launchMedia} from "../../testdata/browser.mjs"

const [url,token] = process.argv.slice(2)
const browser = await launchMedia()
try {
  const {tab,context,room} = await openEditor(browser,url,token)
  await room(1)
  const message = tab.locator("#message_2")
  const quote = message.locator("blockquote")
  async function checkFile() {
    await quote.locator(".attachment__name").waitFor()
    assert.equal(await quote.locator(".attachment__name").textContent(),"moon.jpg")
    assert.equal(await quote.locator(".attachment__size").textContent(),"12.5 KB")
    assert.equal(await quote.locator("img, a, [sgid]").count(),0)
  }
  await checkFile()
  await messageAction(message, "Edit message")
  const edit = message.locator("lexxy-editor [contenteditable=true]")
  await edit.locator("blockquote").filter({hasText:"moon.jpg"}).waitFor()
  // Lexical represents a trailing line break in WebKit with a source-less image.
  assert.equal(await edit.locator('img:not([data-lexical-linebreak="true"]), img[src], img[srcset]').count(),0)
  await edit.press("Control+End")
  await edit.pressSequentially("Still here")
  await edit.press("Control+Enter")
  await edit.waitFor({state:"detached"})
  await message.filter({hasText:"Still here"}).waitFor()
  await checkFile()
  await deleteFrom(tab,context.request,"/rooms/1/messages/1")
  await room(1)
  await quote.filter({hasText:"[file unavailable]"}).waitFor()
  assert.equal(await quote.locator(".attachment__size, img").count(),0)
} finally {
  await browser.close()
}
