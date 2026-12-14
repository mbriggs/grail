import assert from "node:assert/strict"
import {readFileSync} from "node:fs"
import {base, browser} from "./browser.mjs"

try {
  const link = base + readFileSync(0, "utf8")
  const page = await browser.newPage()
  page.setDefaultTimeout(6000)
  await page.goto(link)
  await page.getByLabel("New password").fill("replacement passphrase")
  await page.getByRole("button", {name: "Update password"}).click()
  await page.getByRole("link", {name: "Profile"}).click()
  assert.equal(await page.getByLabel("Email").inputValue(), "ada@example.org")
  await page.getByLabel("Bio").fill("Research & design")
  await page.getByRole("button", {name: "Save"}).click()
  await page.getByText("Settings saved.").waitFor()
  assert.equal(await page.getByLabel("Bio").inputValue(), "Research & design")

  const replay = await browser.newPage()
  replay.setDefaultTimeout(6000)
  await replay.goto(link)
  assert.equal(replay.url(), base + "/session/password_resets/new")
  await replay.getByText("That link has expired. Ask for a new one.").waitFor()
  await replay.getByRole("link", {name: "Back to sign in"}).click()
  await replay.getByLabel("Email address").fill("ada@example.org")
  await replay.getByLabel("Password", {exact:true}).fill("replacement passphrase")
  await replay.getByRole("button", {name: "Sign in"}).click()
  await replay.getByRole("link", {name: "Profile"}).waitFor()
} finally {
  await browser.close()
}
