import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"
import {renewInvitation, signedInPage} from "./actions.mjs"

const [url, admin, inbox] = process.argv.slice(2)
const browser = await launch()
try {
  const settings = await signedInPage(browser, url, admin)
  await settings.goto(url + "/account/edit")
  const invite = settings.getByLabel("Share to invite more people")
  const guest = await browser.newPage()
  guest.setDefaultTimeout(5000)
  const address = guest.getByLabel("Email address")
  const send = async link => {
    await guest.goto(link)
    await address.fill("Grace@example.org")
    await guest.getByRole("button", {name:"Email me a link"}).click()
    await guest.getByText("Check your email for a link to finish signing up.").waitFor()
    const mail = await guest.request.get(inbox)
    assert.equal(mail.status(), 200)
    return new URL(await mail.text(), url).href
  }

  const original = await invite.inputValue()
  const delivered = await send(original)
  const replacement = await renewInvitation(settings)
  assert.equal((await guest.goto(delivered)).status(), 404)
  assert.equal(await address.count(), 0)

  const fresh = await send(replacement)
  await guest.goto(fresh)
  const name = guest.getByLabel("Name", {exact:true})
  const password = guest.getByLabel("Password")
  const save = guest.getByRole("button", {name:"Save"})
  await name.fill("   ")
  await password.fill("first attempt")
  await save.click()
  await guest.getByRole("alert").waitFor({state:"attached"})
  assert.equal(guest.url(), fresh)
  assert.equal(await address.inputValue(), "grace@example.org")
  assert.ok(await address.evaluate(field => field.readOnly))
  assert.equal(await password.inputValue(), "")
  await name.fill("Grace")
  await password.fill("second attempt")
  await save.click()
  await guest.waitForURL("**/rooms/1")
  await guest.goto(url + "/users/me/profile")
  assert.equal(await address.inputValue(), "grace@example.org")
} finally {
  await browser.close()
}
