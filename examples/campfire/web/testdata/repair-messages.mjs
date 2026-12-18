import assert from "node:assert/strict"
import {createRequire} from "node:module"
import {messageAction, readers} from "./actions.mjs"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, admin, reader] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const {page, other} = await readers(browser, url, admin, reader)
  for (const tab of [page, other]) {
    assert.deepEqual(await tab.locator("article message-content").allTextContents(), ["Message unavailable", "Message unavailable"])
  }
  const first = page.locator("#message_1")
  await messageAction(first, "Edit message")
  await first.getByText("Replace its contents", {exact:false}).waitFor()
  const editor = first.locator("[contenteditable=true]")
  await editor.pressSequentially("Restored text")
  await editor.press("Control+Enter")
  for (const tab of [page, other]) {
    await tab.locator("#message_1 message-content").filter({hasText:"Restored text"}).waitFor()
  }
  const second = page.locator("#message_2")
  await messageAction(second, "Edit message")
  page.once("dialog", dialog => dialog.accept())
  await second.getByRole("button", {name:"Delete message"}).click()
  for (const tab of [page, other]) {
    await tab.locator("#message_2").waitFor({state:"detached"})
    assert.equal(await tab.locator("article").count(), 1)
  }
} finally {
  await browser.close()
}
