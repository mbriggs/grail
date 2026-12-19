import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"
import {signedInPage} from "./actions.mjs"

const [url, ada] = process.argv.slice(2)
const browser = await launch()
try {
  const profile = url + "/users/me/profile"
  const first = await signedInPage(browser, url, ada)
  const other = await browser.newPage()
  other.setDefaultTimeout(5000)
  const email = page => page.getByLabel("Email address")
  const save = page => page.getByRole("button", {name:"Save profile"}).click()
  await first.goto(profile)
  await other.goto(profile)
  await email(other).fill("ada@example.org")
  await other.getByLabel("Password").fill("secret123456")
  await other.getByRole("button", {name:"Go", exact:true}).click()
  await other.waitForURL(profile)

  await email(first).fill("ada+new@example.org")
  await first.getByLabel("Current password").fill("secret123456")
  await save(first)
  assert.equal(await email(first).inputValue(), "ada+new@example.org")
  assert.equal(await first.getByLabel("Current password").inputValue(), "")

  // The second device still has the old email in its form. A bio
  // edit would also change the address back, so neither edit may stick.
  const bio = other.getByLabel("Bio", {exact:true})
  const original = await bio.inputValue()
  assert.equal(await email(other).inputValue(), "ada@example.org")
  await bio.fill("Stale draft")
  await save(other)
  await other.getByRole("alert").filter({hasText:"Enter your current password"}).waitFor()
  assert.ok((await other.getByRole("alert").boundingBox()).height > 10, "feedback is clipped")
  assert.equal(await email(other).inputValue(), "ada+new@example.org")
  assert.equal(await bio.inputValue(), original)

  await bio.fill("Fresh draft")
  await save(other)
  await first.reload()
  assert.equal(await first.getByLabel("Bio", {exact:true}).inputValue(), "Fresh draft")
  assert.equal(await email(first).inputValue(), "ada+new@example.org")
} finally {
  await browser.close()
}
