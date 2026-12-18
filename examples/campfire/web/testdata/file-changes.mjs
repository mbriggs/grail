import {deleteFrom, messageAction, post, readers, replace} from "./actions.mjs"
import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url,token,second] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const {page,other} = await readers(browser,url,token,second)
  const errors = []
  for (const tab of [page,other]) tab.on("pageerror",error => errors.push(error))
  await post(page,"Original")
  const id = await page.locator("article").filter({hasText:"Original"}).getAttribute("data-message-id")
  const path = "/rooms/1/messages/"+id
  const card = page.locator("#message_"+id)
  await messageAction(card,"Edit message")
  const draft = card.locator("[contenteditable=true]")
  await draft.filter({hasText:"Original"}).waitFor()
  await replace(draft,"Local draft")

  const session = page.context().request
  const csrf = await page.locator("form:has(#composer) [name=authenticity_token]").inputValue()
  const response = await session.patch(url+path,{maxRedirects:0,multipart:{
    authenticity_token:csrf, "message[attachment]":{name:"draft.txt",mimeType:"text/plain",buffer:Buffer.from("draft")}
  }})
  assert.equal(response.status(),302)
  const file = 'a[download="draft.txt"]'
  await other.locator(file).waitFor()
  assert.doesNotMatch(await other.locator("#message_"+id+" message-content").textContent(), /Original/)
  // A later post on this room's ordered stream proves the edit has arrived.
  await post(other,"After attachment")
  await page.locator("article").filter({hasText:"After attachment"}).waitFor()
  assert.deepEqual(await draft.allTextContents(),["Local draft"])
  await card.getByRole("link",{name:"Close editor and discard changes"}).click()
  await card.locator(file).waitFor()
  await messageAction(card,"Edit message")
  await card.locator(".message__body-content--editing").locator(file).waitFor()
  await deleteFrom(page,session,path)
  await card.waitFor({state:"detached"})
  await other.locator("#message_"+id).waitFor({state:"detached"})
  assert.deepEqual(errors,[])
} finally {
  await browser.close()
}
