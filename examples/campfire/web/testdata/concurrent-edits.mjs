import {delayedFrame, messageAction, post, readers, replace} from "./actions.mjs"
import {launchMedia} from "../../testdata/browser.mjs"
import assert from "node:assert/strict"

const browser = await launchMedia()
try {
  const {page,other} = await readers(browser,...process.argv.slice(2))
  await post(other,"First version")
  const id = await page.locator("article").filter({hasText:"First version"}).getAttribute("data-message-id")
  const frame = tab => tab.locator("#edit_message_"+id)
  const field = tab => frame(tab).locator("[contenteditable=true]")
  const reads = []
  for (const tab of [page,other]) {
    tab.on("request", r => {
      if (r.method() === "GET" && r.url().endsWith("/rooms/1/messages/"+id)) reads.push(tab)
    })
    await messageAction(tab.locator("#message_"+id),"Edit message")
    await field(tab).filter({hasText:"First version"}).waitFor()
  }
  await replace(field(page),"Unsent draft")
  await replace(field(other),"Latest version")
  const cancel = frame(page).getByRole("link",{name:"Close editor and discard changes"})
  await delayedFrame(frame(page),"**/rooms/1/messages/"+id,cancel,async () => {
    await frame(other).getByRole("button",{name:"Save changes"}).click()
    await frame(other).locator("message-content").filter({hasText:"Latest version"}).waitFor()
    // This later post on the ordered stream proves the edit reached the moderator.
    await post(other,"After save")
    await page.getByText("After save",{exact:true}).waitFor()
    assert.equal(await field(page).textContent(),"Unsent draft")
  })
  await frame(page).locator("message-content").filter({hasText:"Latest version"}).waitFor()
  assert.equal(await field(page).count(),0)
  assert.equal(reads.filter(tab => tab === page).length,2,"recheck the stale cancel once")
  assert.equal(reads.filter(tab => tab === other).length,1,"use the save redirect when both copies agree")
} finally {
  await browser.close()
}
