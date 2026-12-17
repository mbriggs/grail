import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url,admin] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const context = await browser.newContext({colorScheme:"light"})
  context.setDefaultTimeout(5000)
  await context.addCookies([{url,name:"session_token",value:admin}])
  const page = await context.newPage()
  const profile = url+"/users/me/profile"
  const check = async (choice, background) => {
    await page.waitForFunction(color => getComputedStyle(document.body).backgroundColor === color,
      background === "dark" ? "oklch(0 0 0)" : "oklch(1 0 0)")
    assert.equal(await page.locator("html").getAttribute("data-color-scheme"), choice === "auto" ? null : choice)
    for (const [scheme, color] of [["light","#ffffff"],["dark","#000000"]]) {
      const meta = page.locator(`meta[name="theme-color"][content="${color}"]`)
      assert.equal(await meta.getAttribute("media"), choice === "auto" ? `(prefers-color-scheme: ${scheme})` : choice === scheme ? "all" : "not all")
    }
    if (page.url() === profile) assert.equal(await page.locator('[name="color_scheme"]:checked').inputValue(),choice)
  }
  await page.goto(profile)
  await check("auto","light")
  for (const width of [390,1280]) {
    await page.setViewportSize({width,height:844})
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth <= innerWidth))
    if (process.env.ONCE_CAPTURE) {
      await page.getByRole("group",{name:"Appearance"}).screenshot({path:process.env.ONCE_CAPTURE+"appearance-"+width+".png"})
    }
  }
  await page.getByLabel("Always dark").check()
  await check("dark","dark")
  await page.reload()
  await check("dark","dark")
  await page.emulateMedia({colorScheme:"dark"})
  await page.getByLabel("Always light").check()
  await check("light","light")
  await page.getByLabel("Same as device").check()
  await page.reload()
  await check("auto","dark")

  const other = await context.newPage()
  await other.goto(profile)
  await other.getByLabel("Always light").check()
  await page.evaluate(()=>document.dispatchEvent(new Event("visibilitychange")))
  await check("light","light")
  await page.goto(url+"/rooms/1")
  await check("light","light")
  await other.getByLabel("Always dark").check()
  await page.evaluate(()=>document.dispatchEvent(new Event("turbo:load")))
  await check("dark","dark")
  await page.goto(profile)
  await check("dark","dark")

  // The initial document must paint correctly even before scripts run.
  const plain = await browser.newContext({javaScriptEnabled:false,colorScheme:"light"})
  plain.setDefaultTimeout(5000)
  await plain.addCookies([{url,name:"session_token",value:admin}])
  const initial = await plain.newPage()
  for (const value of ["dark","invalid"]) {
    await plain.addCookies([{url,name:"color_scheme",value}])
    await initial.goto(profile)
    assert.equal(await initial.locator('[name=color_scheme]:checked').inputValue(),value === "dark" ? "dark" : "auto")
    assert.equal(await initial.locator("html").getAttribute("data-color-scheme"),value === "dark" ? "dark" : null)
    assert.equal(await initial.locator('meta[content="#000000"]').getAttribute("media"),value === "dark" ? "all" : "(prefers-color-scheme: dark)")
  }
} finally {
  await browser.close()
}
