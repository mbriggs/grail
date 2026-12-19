import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"
import {signedInPage} from "./actions.mjs"

const [url, admin] = process.argv.slice(2)
const browser = await launch()
try {
  const settings = await signedInPage(browser, url, admin)
  await settings.goto(url + "/account/edit")
  const link = settings.getByLabel("Share to invite more people")
  const original = await link.inputValue()
  const guest = await browser.newPage()
  guest.setDefaultTimeout(5000)
  const address = "grace+chat@example.org"
  const signup = async (page, invite, password) => {
    await page.goto(invite)
    await page.getByLabel("Name", {exact:true}).fill("Grace")
    await page.getByLabel("Email address").fill(address)
    await page.getByLabel("Password").fill(password)
  }
  const save = page => page.getByRole("button", {name:"Save"}).click()
  await signup(guest, original, "first attempt")
  await settings.getByRole("button", {name:"Regenerate join link"}).click()
  await settings.waitForFunction(old => document.querySelector("#invite_url")?.value !== old, original)
  const replacement = await link.inputValue()
  const stale = guest.waitForResponse(r => r.url() === original && r.request().method() === "POST")
  await save(guest)
  assert.equal((await stale).status(), 404)

  // Another device submits the replacement first. The original device
  // must sign in with the registered password, even with a fresh link.
  const other = await browser.newPage()
  other.setDefaultTimeout(5000)
  await signup(guest, replacement, "second attempt")
  await signup(other, replacement, "registered password")
  await save(other)
  await other.waitForURL("**/rooms/1")
  await save(guest)
  await guest.waitForURL("**/session/new?*")
  assert.equal(await guest.getByLabel("Email address").inputValue(), address)
  const password = guest.getByLabel("Password", {exact:true})
  assert.equal(await password.inputValue(), "")
  assert.ok(!(await guest.context().cookies()).some(cookie => cookie.name === "session_token"))
  await password.fill("registered password")
  await guest.getByRole("button", {name:"Go", exact:true}).click()
  await guest.waitForURL("**/rooms/1")
  await guest.goto(url + "/users/me/profile")
  assert.equal(await guest.getByLabel("Email address").inputValue(), address)
} finally {
  await browser.close()
}
