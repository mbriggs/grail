import assert from "node:assert/strict"
import {launchMedia} from "../../testdata/browser.mjs"
import {cableConnection} from "./connection.mjs"
import {messageAction, nextPost, post, readers} from "./actions.mjs"

// Somebody deletes a message while its author is editing it.
const [url, ada, member] = process.argv.slice(2)
const browser = await launchMedia()
try {
  const {page:admin, other:author} = await readers(browser, url, ada, member)
  for (const tab of [admin, author]) tab.on("dialog", dialog => dialog.accept())
  const message = (tab, text) => tab.locator("[data-stream] article").filter({hasText:text})
  const editor = author.locator("[data-stream] lexxy-editor:not([inert]) [contenteditable=true]")
  const kept = text => author.locator("#outbox .message").filter({hasText:text + " (This edit wasn’t saved"})
  async function edit(text, more) {
    await post(author, text)
    await message(admin, text).waitFor()
    await messageAction(message(author, text), "Edit message")
    await editor.waitFor()
    if (!more) return
    await editor.press("End")
    await editor.pressSequentially(more)
  }
  async function remove(text) {
    await messageAction(message(admin, text), "Edit message")
    await admin.getByRole("button", {name:"Delete message"}).click()
    await message(admin, text).waitFor({state:"detached"})
  }

  await edit("Live", " and longer")
  await remove("Live")
  await kept("Live and longer").waitFor()
  await editor.waitFor({state:"detached"})
  await cableConnection(author, "disconnect")
  await cableConnection(author, "connect")
  assert.equal(await kept("Live and longer").count(), 1)

  await edit("Away", " and longer")
  await cableConnection(author, "disconnect")
  await remove("Away")
  await cableConnection(author, "connect")
  await kept("Away and longer").waitFor()

  // A delete that failed says nothing about a later one.
  await edit("Refused", " once")
  await nextPost(author, "**/*", route => route.fulfill({status:503, body:""}))
  await author.getByRole("button", {name:"Delete message"}).click()
  await author.getByRole("alert").filter({hasText:"Could not delete"}).waitFor()
  await editor.press("End")
  await editor.pressSequentially(" more")
  await remove("Refused")
  await kept("Refused once more").waitFor()

  // Nor does deleting a boost.
  await post(author, "Boosted")
  await message(admin, "Boosted").waitFor()
  await messageAction(message(author, "Boosted"), "New boost").catch(() => {})
  const reaction = message(author, "Boosted").getByRole("combobox")
  await reaction.fill("Nice")
  await reaction.press("Enter")
  await message(author, "Boosted").locator(".boost-content").click()
  await message(author, "Boosted").getByRole("button", {name:"Delete this boost"}).click()
  await message(author, "Boosted").locator(".boost").waitFor({state:"detached"})
  await messageAction(message(author, "Boosted"), "Edit message")
  await editor.press("End")
  await editor.pressSequentially(" once")
  await remove("Boosted")
  await kept("Boosted once").waitFor()

  // Nothing was typed, or the author deleted it.
  await edit("Untouched")
  await remove("Untouched")
  await editor.waitFor({state:"detached"})
  await edit("Mine", " to delete")
  await author.getByRole("button", {name:"Delete message"}).click()
  await editor.waitFor({state:"detached"})
  await author.reload()
  await author.waitForSelector("[data-connected]", {state:"attached"})
  await kept("Away and longer").waitFor()
  assert.equal(await author.locator("#outbox .message").count(), 4)

  await kept("Live and longer").getByRole("button", {name:"Restore draft"}).click()
  assert.equal((await author.locator("#composer [contenteditable=true]").innerText()).trim(), "Live and longer")

  // Leaving the page with an edit open, as an expired session does.
  await author.getByRole("button", {name:"Dismiss"}).first().click()
  await edit("Interrupted", " by a reload")
  await author.evaluate(() => location.reload())
  await author.waitForSelector("[data-connected]", {state:"attached"})
  await author.locator("#outbox .message").filter({hasText:"Interrupted by a reload (This edit wasn’t saved.)"}).waitFor()

  // A composer that was in use before its editor loaded stays a plain field.
  await post(author, "Discarded")
  const plain = await author.context().newPage()
  const late = Promise.withResolvers()
  await plain.route(/\/composer(-[0-9a-f]+)?\.js/, async route => { await late.promise; await route.continue() })
  await plain.goto(url + "/rooms/1", {waitUntil:"commit"})
  await plain.locator("textarea#composer").fill("Typed early")
  late.resolve()
  await plain.waitForSelector("[data-connected]", {state:"attached"})
  for (const text of ["Discarded", "Interrupted"]) {
    await messageAction(message(plain, text), "Edit message")
    await plain.locator("[data-stream] textarea[name], [data-stream] lexxy-editor:not([inert]) [contenteditable=true]").fill(text + " again")
    await remove(text)
    await plain.locator("#outbox .message").filter({hasText:text + " again (This edit wasn’t saved"}).waitFor()
  }
  await plain.locator("#outbox .message").filter({hasText:"Discarded"}).getByRole("button", {name:"Dismiss"}).click()
  assert.equal(await plain.locator("textarea#composer").inputValue(), "Typed early")
  await plain.reload()
  await plain.locator("#outbox .message").filter({hasText:"Interrupted again (This edit wasn’t saved"}).waitFor()
  assert.equal(await plain.locator("#outbox .message").count(), 1)
  await plain.close()

  // The message goes while its edit is on the way, and then the save fails too.
  await edit("Crossing", " over")
  const answer = Promise.withResolvers()
  await nextPost(author, "**/*", async route => { await answer.promise; await route.fulfill({status:503, body:""}) })
  await author.getByRole("button", {name:"Save changes"}).click()
  await remove("Crossing")
  await author.locator("#outbox .message").filter({hasText:"Crossing over (This edit may not have been saved.)"}).waitFor()
  answer.resolve()

  // An administrator opens a message before it is read out.
  await admin.evaluate(() => {
    window.said = []
    const region = document.getElementById("announcements")
    new MutationObserver(() => window.said.push(region.innerText.trim())).observe(region, {childList:true})
  })
  await author.locator("#composer [contenteditable=true]").fill("")
  await post(author, "Opened at once")
  await message(admin, "Opened at once").evaluate(article => article.querySelector("message-content").remove())
  await admin.waitForTimeout(1200)
  await post(author, "Afterwards")
  await admin.waitForFunction(() => window.said.at(-1)?.endsWith("Afterwards"))
} finally {
  await browser.close()
}
