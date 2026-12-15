import assert from "node:assert/strict"
import {base, browser} from "./browser.mjs"

try {
  const page = await browser.newPage()
  page.setDefaultTimeout(6000)
  const target = base + "/searches?q=tea%20and%20coffee"
  await page.goto(target)
  assert.equal(page.url(), base + "/session/new")
  const submit = page.getByRole("button", {name: "Sign in"})
  await page.getByLabel("Email address").fill("ada@example.org")
  await page.getByLabel("Password", {exact: true}).fill("wrong")
  await submit.click()
  await page.getByRole("alert").waitFor()
  // A background fetch must not take over the navigation.
  await page.evaluate(() => fetch("/rooms/1").then(r => r.text()))
  await page.getByLabel("Password", {exact: true}).fill("secret123456")
  await submit.click()
  await page.waitForURL(target)
  assert.equal((await page.context().cookies()).some(c => c.name === "return_to"), false)
} finally {
  await browser.close()
}
