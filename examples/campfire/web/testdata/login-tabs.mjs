import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"

const url = process.argv[2]
const browser = await launch()
try {
  const context = await browser.newContext()
  context.setDefaultTimeout(5000)
  const first = await context.newPage()
  const other = await context.newPage()
  const target = "/users/me/profile?tab=security&from=one%20%26%20two"
  const destination = page => page.locator('input[name="return_to"]').inputValue()
  await first.goto(url + target)
  assert.equal(await destination(first), target)
  await other.goto(url + "/rooms/1")
  assert.equal(await destination(other), "/rooms/1")

  // Both tabs share cookies. A retry must carry the first form's path
  // even though the most recent navigation was in the other tab.
  const submit = first.getByRole("button", {name:"Go", exact:true})
  await first.getByLabel("Email address").fill("ada@example.org")
  await first.getByLabel("Password").fill("wrong")
  await submit.click()
  await first.getByRole("alert").waitFor()
  assert.equal(await destination(first), target)
  assert.equal(await first.getByLabel("Password").inputValue(), "")
  await other.goto(url + "/account/edit")
  assert.equal(await destination(other), "/account/edit")
  await first.getByLabel("Password").fill("secret123456")
  await submit.click()
  await first.waitForURL(url + target)
  await first.getByRole("button", {name:"Log out"}).waitFor()
  assert.equal((await context.cookies()).some(c => c.name === "sign_in_destination"), false)
  await other.goto(url + "/account/edit")
  await other.getByLabel("Account name").waitFor()
} finally {
  await browser.close()
}
