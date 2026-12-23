import assert from "node:assert/strict"

const {launchBrowser} = await import(process.env.GRAIL_BROWSER_MODULE)
const browser = await launchBrowser()
try {
  const page = await browser.newPage()
  await page.goto(process.argv[2])
  assert.equal(await page.locator("h1").textContent(), process.argv[3])
} finally {
  await browser.close()
}
