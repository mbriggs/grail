import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const url = process.argv[2]
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage({colorScheme:"dark", reducedMotion:"reduce"})
  page.setDefaultTimeout(5000)
  const errors = []
  page.on("pageerror", e => errors.push(e))
  const target = "/account/edit?section=style&tab=one%20two"
  await page.goto(url + target)
  assert.equal(await page.title(),"Sign in")
  assert.equal(await page.locator("legend").innerText(),"37signals")
  const email = page.getByLabel("Email address")
  const password = page.getByLabel("Password")
  assert.ok(await email.evaluate(e => e === document.activeElement))
  assert.equal(await password.getAttribute("maxlength"),"72")
  assert.equal(await page.getByText("Forgot your password?").getAttribute("href"),"/session/password_resets/new")
  assert.equal(await page.getByRole("link",{name:"david@37signals.com"}).getAttribute("href"),"mailto:david@37signals.com")
  for (const width of [390,1280]) {
    await page.setViewportSize({width,height:844})
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
    const panel = await page.locator(".panel").boundingBox()
    assert.ok(Math.abs(panel.x*2 + panel.width - width) < 2)
    assert.ok(await page.getByAltText("Account logo").evaluate(e => e.naturalWidth > 0))
    if (process.env.ONCE_CAPTURE) await page.screenshot({path:process.env.ONCE_CAPTURE+width+".png",caret:"initial"})
  }
  for (const width of [390,1280]) {
    await page.setViewportSize({width,height:844})
    const menus = await page.locator("details").all()
    assert.equal(menus.length,2)
    for (const menu of menus) {
      await menu.locator("summary").click()
      assert.equal(await menu.locator("dd").count(),7)
      const box = await menu.locator(".language-list-menu").boundingBox()
      assert.ok(box.x >= 0 && box.x + box.width <= width, JSON.stringify(box))
      await page.keyboard.press("Escape")
      await menu.locator("dl").waitFor({state:"hidden"})
    }
  }
  await email.fill("ada@example.org")
  await password.fill("do not echo")
  const submit = page.getByRole("button",{name:"Go",exact:true})
  await submit.click()
  await page.locator(".panel.shake").waitFor()
  assert.match(await page.getByRole("alert").textContent(),/password/)
  assert.equal(await password.inputValue(),"")
  assert.equal(await email.inputValue(),"ada@example.org")
  await password.fill("secret123456")
  await submit.click()
  await page.waitForURL(url + target)
  await page.getByLabel("Account name").waitFor()
  assert.deepEqual(errors,[])
} finally {
  await browser.close()
}
