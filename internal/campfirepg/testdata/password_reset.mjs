import assert from "node:assert/strict"
import {readFileSync} from "node:fs"
import {base, browser} from "./browser.mjs"

try {
  const link = base + readFileSync(0, "utf8")
  const page = await browser.newPage()
  page.setDefaultTimeout(6000)
  const profile = base + "/users/me/profile"
  await page.goto(profile)
  assert.equal(page.url(), base + "/session/new")
  await page.goto(link)
  await page.getByLabel("New password").fill("replacement passphrase")
  await page.getByRole("button", {name: "Update password"}).click()
  await page.waitForURL(profile)
  assert.equal((await page.context().cookies()).some(c => c.name === "return_to"), false)
  assert.equal(await page.getByLabel("Email").inputValue(), "ada@example.org")
  const avatar = page.getByLabel("Avatar")
  assert.equal(await avatar.evaluate(input => input.form.enctype), "multipart/form-data")
  await avatar.setInputFiles({name: "private.png", mimeType: "image/png", buffer: Buffer.from("bad")})
  await page.getByLabel("New password").fill("discard this password")
  await page.getByLabel("Current password").fill("discard this challenge")
  await page.getByLabel("Bio").fill("discard this edit")
  await page.getByRole("button", {name: "Save"}).click()
  await page.getByRole("alert").waitFor()
  assert.equal(await page.getByLabel("Bio").inputValue(), "")
  assert.equal(await avatar.inputValue(), "")
  for (const label of ["New password", "Current password"]) {
    const input = page.getByLabel(label)
    assert.equal(await input.getAttribute("type"), "password")
    assert.equal(await input.getAttribute("value"), null)
    assert.equal(await input.inputValue(), "")
  }
  assert.doesNotMatch(await page.content(), /discard this|private[.]png/)
  const png = await page.evaluate(() => document.createElement("canvas").toDataURL().split(",")[1])
  await avatar.setInputFiles({name: "new.png", mimeType: "image/png", buffer: Buffer.from(png, "base64")})
  await page.getByLabel("Bio").fill("Research & design")
  await page.getByRole("button", {name: "Save"}).click()
  await page.getByText("Settings saved.").waitFor()
  assert.equal(await page.getByLabel("Bio").inputValue(), "Research & design")

  const image = page.getByRole("img", {name: "Current avatar"})
  assert.equal(await image.evaluate(async img => { await img.decode(); return img.naturalWidth }), 300)
  await page.getByLabel("Bio").fill("Unsaved edit")
  const fallback = page.waitForResponse(base + "/assets/default-avatar.svg")
  await page.getByRole("button", {name: "Remove avatar"}).click()
  await fallback
  assert.equal(await page.getByLabel("Bio").inputValue(), "Research & design")

  const context = await browser.newContext()
  const replay = await context.newPage()
  replay.setDefaultTimeout(6000)
  await replay.goto(link)
  assert.equal(replay.url(), base + "/session/password_resets/new")
  await replay.getByText("That link has expired. Ask for a new one.").waitFor()
  await replay.getByRole("link", {name: "Back to sign in"}).click()
  await replay.getByLabel("Email address").fill("ada@example.org")
  await replay.getByLabel("Password", {exact:true}).fill("replacement passphrase")
  await replay.getByRole("button", {name: "Sign in"}).click()
  await replay.getByRole("link", {name: "Profile"}).waitFor()

  const editor = await context.newPage()
  editor.setDefaultTimeout(6000)
  await editor.goto(base + "/users/me/profile")
  await editor.getByLabel("Bio").fill("Stale edit")
  await replay.getByRole("button", {name: "Sign out"}).click()
  await replay.waitForURL(base + "/session/new")
  const [response] = await Promise.all([
    editor.waitForResponse(r => r.request().method() === "POST" && r.url() === base + "/users/me/profile"),
    editor.getByRole("button", {name: "Save"}).click()
  ])
  assert.equal(response.status(), 403)
  await editor.goto(base + "/users/me/profile")
  assert.equal(editor.url(), base + "/session/new")
} finally {
  await browser.close()
}
