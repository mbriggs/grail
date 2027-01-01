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
  await first.getByRole("status").filter({hasText:"✓"}).waitFor()
  assert.equal(await email(first).inputValue(), "ada+new@example.org")
  assert.equal(await first.getByLabel("Current password").inputValue(), "")

  // The second device still has the old email in its form. A bio
  // edit would also change the address back, so neither edit may be saved.
  const bio = other.getByLabel("Bio", {exact:true})
  assert.equal(await email(other).inputValue(), "ada@example.org")
  await bio.fill("Stale draft")
  await save(other)
  await other.getByRole("alert").filter({hasText:"Enter your current password"}).waitFor()
  assert.ok((await other.getByRole("alert").boundingBox()).height > 10, "feedback is clipped")
  await other.getByRole("alert").filter({hasText:"Your saved email address is ada+new@example.org."}).waitFor()
  assert.equal(await bio.inputValue(), "Stale draft")
  assert.equal(await email(other).inputValue(), "ada@example.org")
  await first.reload()
  assert.notEqual(await first.getByLabel("Bio", {exact:true}).inputValue(), "Stale draft")

  await email(other).fill("ada+new@example.org")
  await bio.fill("Fresh draft")
  await save(other)
  await other.getByRole("status").filter({hasText:"✓"}).waitFor()
  await first.reload()
  assert.equal(await first.getByLabel("Bio", {exact:true}).inputValue(), "Fresh draft")
  assert.equal(await email(first).inputValue(), "ada+new@example.org")
} finally {
  await browser.close()
}
