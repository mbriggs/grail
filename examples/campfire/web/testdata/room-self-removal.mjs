import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"

const [url, owner, member] = process.argv.slice(2)
const browser = await launch()
try {
  const visit = async (value, path) => {
    const context = await browser.newContext()
    const page = await context.newPage()
    context.setDefaultTimeout(5000)
    await context.addCookies([{url, name:"session_token", value}])
    await page.goto(url + path)
    return page
  }
  const reader = await visit(member, "/rooms/2")
  await reader.locator('[data-connected][data-room="2"]').waitFor({state:"attached"})
  const editor = await visit(owner, "/rooms/opens/2/edit")
  const stale = await editor.context().newPage()
  await stale.goto(editor.url())
  await editor.getByLabel("Room name").fill("Private office")
  await editor.getByText("Give only some access to this room").click()
  await editor.getByLabel("Ada", {exact:true}).uncheck()

  const saveAndReturnHome = async page => {
    const action = page.url().replace(/\/edit$/, "")
    const reply = page.waitForResponse(r => r.url() === action && r.request().method() === "POST")
    await page.getByRole("button", {name:"Save room"}).click()
    assert.equal((await reply).headers().location, "/")
    await page.waitForURL("**/rooms/1")
    const alert = page.getByText("Room not found or inaccessible")
    await alert.waitFor()
    assert.equal(await page.locator('#shared-rooms a[href="/rooms/2"]').count(), 0)
    await page.reload()
    assert.equal(await alert.count(), 0)
  }
  await saveAndReturnHome(editor)
  await reader.getByRole("heading", {name:"Private office"}).waitFor()
  await reader.locator('#room-settings[href="/rooms/closeds/2/edit"]').waitFor()

  // The old form still offers to save an open room. The former member
  // must not be able to restore access by submitting it.
  await saveAndReturnHome(stale)
  await reader.reload()
  await reader.getByRole("heading", {name:"Private office"}).waitFor()
  await reader.locator("#room-settings").click()
  await reader.waitForURL("**/rooms/closeds/2/edit")
  assert.deepEqual(await reader.locator("[data-member] strong").allTextContents(), ["<em>Kevin</em>"])
} finally {
  await browser.close()
}
