import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url,admin] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const context = await browser.newContext()
  await context.addCookies([{url,name:"session_token",value:admin}])
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.goto(url+"/account/edit")
  await page.getByRole("link",{name:"Custom CSS"}).click()
  const link = page.locator('link[rel=stylesheet][href^="/account/custom_styles"]')
  const input = page.getByRole("textbox",{name:"Custom CSS"})
  const save = page.getByRole("button",{name:"Save changes"})
  const saveCSS = async (value,shortcut) => {
    await input.fill(value)
    await Promise.all([page.waitForNavigation(), shortcut ? input.press(shortcut) : save.click()])
    assert.equal(await input.inputValue(),value)
    assert.equal(await page.getByRole("status").textContent(),"✓")
    assert.equal(await page.locator("#injected").count(),0)
  }
  assert.equal(await link.count(),0)
  await saveCSS('body { outline-color: rgb(1, 2, 3); } </style></textarea><h1 id="injected">Injected</h1>',"Control+Enter")
  const first = await link.getAttribute("href")
  assert.equal(await page.evaluate(()=>getComputedStyle(document.body).outlineColor),"rgb(1, 2, 3)")
  await saveCSS("body { outline-color: rgb(4, 5, 6); }","Meta+Enter")
  assert.notEqual(await link.getAttribute("href"),first)
  assert.equal(await page.evaluate(()=>getComputedStyle(document.body).outlineColor),"rgb(4, 5, 6)")
  await saveCSS("")
  assert.equal(await link.count(),0)
} finally {
  await browser.close()
}
