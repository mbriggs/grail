import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const context = await browser.newContext()
  context.setDefaultTimeout(5000)
  context.on("page", page => {
    page.on("pageerror", e => console.error(e))
    page.on("response", r => {if(r.status() >= 400) console.error(r.status(),r.url())})
  })
  const page = await context.newPage()
  await page.goto(process.argv[2])
  await page.getByLabel("Name").fill("Ada")
  await page.getByLabel("Email address").fill("ada@example.org")
  await page.getByLabel("Password").fill("secret123456")
  await page.getByRole("button", {name:"Save"}).click()
  await page.waitForSelector("[data-connected]", {state: "attached"})
  const other = await context.newPage()
  await other.goto(page.url())
  await other.waitForSelector("[data-connected]", {state: "attached"})
  await page.getByRole("textbox", {name:"Message"}).fill("<strong>Hello</strong><script>throw 'unsafe'</script>")
  await page.getByRole("button", {name:"Send"}).click()
  for (const tab of [other,page]) {
    await tab.locator("article").getByText("Hello").waitFor()
    assert.equal(await tab.locator("article").count(),1)
    assert.equal(await tab.locator("article script").count(),0)
    assert.equal(await tab.locator(".message__author").textContent(),"Ada")
  }
} finally {
  await browser.close()
}
