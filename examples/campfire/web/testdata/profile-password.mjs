import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"
import {openEditor} from "./editor.mjs"
import {signedInPage} from "./actions.mjs"

const [url, ada, second] = process.argv.slice(2)
const browser = await launch()
try {
  const {context, tab, field, room, restored} = await openEditor(browser, url, ada)
  await room(1)
  const other = await signedInPage(browser, url, second)
  await other.goto(url + "/rooms/1")
  await other.locator("[data-connected]").waitFor({state:"attached"})
  const message = "Draft from before the password change"
  await field.pressSequentially(message)

  const profile = await context.newPage()
  await profile.goto(url + "/users/me/profile")
  await profile.getByLabel("Current password").fill("secret123456")
  await profile.getByLabel("New password").fill("different passphrase")
  await profile.getByRole("button",{name:"Save profile"}).click()
  await profile.getByRole("status").filter({hasText:"✓"}).waitFor()
  await other.locator("[data-connected]").waitFor({state:"detached"})
  await other.reload()
  await other.waitForURL("**/session/new*")

  // The first tab now shares the new login but still has the old form.
  await restored(message)
  const isMessage = request => request.method() === "POST" && request.url() === url + "/rooms/1/messages"
  const write = response => isMessage(response.request())
  let attempts = 0
  tab.on("request", request => { if (isMessage(request)) attempts++ })
  const rejected = tab.waitForResponse(write)
  await field.press("Enter")
  assert.equal((await rejected).status(),403)
  await restored(message)
  const status = tab.getByRole("status").filter({hasText:"Could not confirm"})
  assert.match(await status.textContent(), /reload/i)

  await tab.reload()
  await restored(message)
  await tab.locator("[data-connected]").waitFor({state:"attached"})
  const sent = tab.locator("[data-stream] article").filter({hasText:message})
  assert.equal(await sent.count(),0)
  assert.equal(attempts,1)
  const retry = tab.waitForResponse(write)
  await field.press("Enter")
  assert.ok((await retry).ok())
  await sent.waitFor()
  await tab.reload()
  await sent.waitFor()
  assert.equal(await sent.count(),1)
  assert.equal(attempts,2)
} finally {
  await browser.close()
}
