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
  for (const width of [390, 1280]) {
    await page.setViewportSize({width, height: 850})
    const card = await page.locator(".nametag").boundingBox()
    assert.ok(card.x >= 0 && card.x + card.width <= width + 1)
    assert.ok(await page.locator(".nametag__lanyard").evaluate(image => image.naturalWidth > 0))
    if (process.env.ONCE_CAPTURE) await page.screenshot({path: process.env.ONCE_CAPTURE + width + ".png"})
  }
  await page.locator("summary").first().click()
  assert.equal(await page.locator("details[open] dd").count(), 7)
  await page.keyboard.press("Escape")
  assert.equal(await page.locator("details[open]").count(), 0)
  await page.getByLabel("Name").fill("Ada")
  await page.getByLabel("Email address").fill("ada@example.org")
  await page.getByLabel("Password").fill("secret123456")
  await page.getByRole("button", {name:"Save"}).click()
  await page.waitForSelector("[data-connected]", {state: "attached"})
  const invite = await context.newPage()
  await invite.goto(new URL("/account/edit", page.url()).href)
  const link = await invite.locator("#invite_url").getAttribute("href")
  const guest = await browser.newContext()
  guest.setDefaultTimeout(5000)
  const other = await guest.newPage()
  await other.goto(new URL(link, page.url()).href)
  await other.getByLabel("Name").fill("Grace")
  await other.getByLabel("Email address").fill("grace@example.org")
  await other.getByLabel("Password").fill("different secret")
  await other.getByRole("button", {name:"Save"}).click()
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
