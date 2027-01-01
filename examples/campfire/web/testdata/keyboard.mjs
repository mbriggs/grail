import assert from "node:assert/strict"
import {launchMedia} from "../../testdata/browser.mjs"
import {cableConnection} from "./connection.mjs"
import {post, readers} from "./actions.mjs"

const [url, ada, member] = process.argv.slice(2)
const browser = await launchMedia()
// Safari leaves links out of Tab unless a setting or Option says otherwise.
const tab = browser.browserType().name() === "webkit" && process.platform === "darwin" ? "Alt+Tab" : "Tab"
try {
  const {page, other} = await readers(browser, url, ada, member)
  page.on("dialog", dialog => dialog.accept())
  const focused = () => page.evaluate(() => {
    const at = document.activeElement
    return [at.closest("article")?.id ?? "", at.getAttribute("aria-label") ?? at.textContent.trim()].join(" ").trim()
  })
  const isFocused = locator => locator.evaluate(node => node === document.activeElement || node.contains(document.activeElement))
  // Move as a person does, so a control that can't be reached fails the test.
  async function reach(locator, key = tab) {
    for (let i = 0; i < 80; i++) {
      if (await locator.count() && await isFocused(locator)) return
      await page.keyboard.press(key)
    }
    assert.fail("never reached " + locator + " from " + await focused())
  }
  async function settles(locator, what) {
    for (let i = 0; i < 50; i++) {
      if (await locator.count() && await isFocused(locator)) return
      await page.waitForTimeout(100)
    }
    assert.fail(what + " left the focus on: " + (await focused() || "nothing"))
  }
  const message = text => page.locator("article").filter({hasText:text})
  const options = text => message(text).getByRole("button", {name:"Message options"})
  const composer = page.locator("#composer")
  const back = "Shift+" + tab

  await reach(composer)
  for (const text of ["First", "Second", "Third"]) {
    await page.keyboard.type(text)
    await page.keyboard.press("Enter")
    await message(text).waitFor()
  }

  // React.
  await reach(options("Second"), back)
  await page.keyboard.press("Enter")
  await reach(message("Second").getByRole("link", {name:"New boost"}))
  await page.keyboard.press("Enter")
  await settles(message("Second").getByRole("combobox"), "opening the boost form")
  await page.keyboard.type("Nice")
  await page.keyboard.press("Enter")
  await message("Second").locator(".boost").waitFor()
  await settles(options("Second"), "sending a boost")

  // Edit, with somebody else writing meanwhile. Then cancel an edit.
  await page.keyboard.press("Enter")
  await reach(message("Second").getByRole("link", {name:"Edit message"}))
  await page.keyboard.press("Enter")
  const editor = page.locator(".message__body-content--editing [contenteditable=true]")
  await settles(editor, "opening the editor")
  await post(other, "Interruption")
  await message("Interruption").waitFor()
  assert.ok(await isFocused(editor), "a new message took the focus")
  await page.keyboard.press("End")
  await page.keyboard.type(" changed")
  await page.keyboard.press("Control+Enter")
  await message("Second changed").locator("message-content").waitFor()
  await settles(options("Second changed"), "saving an edit")
  await page.keyboard.press("Enter")
  await reach(message("Second changed").getByRole("link", {name:"Edit message"}))
  await page.keyboard.press("Enter")
  await settles(editor, "opening the editor again")
  await page.keyboard.press("Escape")
  await settles(options("Second changed"), "cancelling an edit")

  // Delete.
  await page.keyboard.press("Enter")
  await reach(message("Second changed").getByRole("link", {name:"Edit message"}))
  await page.keyboard.press("Enter")
  await settles(editor, "opening the editor to delete")
  await reach(page.getByRole("button", {name:"Delete message"}))
  await page.keyboard.press("Enter")
  await message("Second changed").waitFor({state:"detached"})
  await settles(options("Third"), "deleting a message")

  // The list of rooms changes under the focus.
  const room = page.locator("#shared-rooms a").first()
  await reach(room, back)
  const before = await room.elementHandle()
  await page.evaluate(async () => {
    const {cable} = await import("/assets/turbo.min.js")
    const {subscriptions} = (await cable.getConsumer()).subscriptions
    subscriptions.find(s => JSON.parse(s.identifier).channel === "SidebarChannel").received("refresh")
  })
  await page.waitForFunction(node => !node.isConnected, before)
  await settles(room, "refreshing the rooms")

  // A lost connection pauses the composer, and the draft carries on afterwards.
  await reach(composer)
  await page.keyboard.type("Half a ")
  await cableConnection(page, "disconnect")
  await page.locator("#offline").waitFor({timeout:10000})
  await cableConnection(page, "connect")
  await page.locator("#offline").waitFor({state:"hidden"})
  await settles(composer, "reconnecting")
  await page.keyboard.type("sentence")
  await page.keyboard.press("Enter")
  await message("Half a sentence").waitFor()

  await reach(page.getByRole("link", {name:"Search"}), back)
  await page.keyboard.press("Enter")
  await page.waitForURL("**/searches*")
  await reach(page.getByRole("searchbox"))
  await page.keyboard.type("sentence")
  await page.keyboard.press("Enter")
  await page.locator("article").filter({hasText:"Half a sentence"}).waitFor()
} finally {
  await browser.close()
}
