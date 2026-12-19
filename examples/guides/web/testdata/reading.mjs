import assert from "node:assert/strict"

// Visit every page the site claims is ready to read.
export async function readSite(browser, origin) {
  const page = await browser.newPage({colorScheme:"dark"})
  page.setDefaultTimeout(6000)
  const examples = new Map()
  const errors = []
  page.on("pageerror", error => errors.push(error.message))
  assert.equal((await page.request.get(origin+"/up")).status(),200)
  const xml = await (await page.request.get(origin+"/sitemap.xml")).text()
  const pages = Array.from(xml.matchAll(/<loc>(.*?)<\/loc>/g), m=>new URL(m[1]).pathname)
  assert.ok(pages.includes("/guides/getting-started"))
  for (const path of pages) {
    await page.goto(origin+path)
    assert.equal(await page.locator("h1").count(),1,path)
    assert.equal(await page.locator("html").getAttribute("data-theme"),"dark",path)
    assert.equal(await page.locator("pre code:not(.hljs)").count(),0,path)
    const blocks = await page.locator("article pre code").allTextContents()
    if (blocks.length) examples.set(path,blocks)
    for (const width of [320,360,768,1280]) {
      await page.setViewportSize({width,height:800})
      assert.ok(await page.evaluate(()=>document.body.scrollWidth<=innerWidth),path+" at "+width)
    }
  }
  assert.deepEqual(errors,[])

  await page.goto(origin+"/guides/getting-started")
  await page.keyboard.press("Tab")
  assert.equal(await page.locator(":focus").getAttribute("href"),"#main")
  await page.keyboard.press("Enter")
  await page.waitForURL("**#main")
  const search = page.locator("#search")
  await search.focus()
  await page.keyboard.press("Enter")
  await page.getByRole("searchbox").fill("stock")
  const results = page.getByRole("navigation",{name:"Search results"})
  const links = results.getByRole("link")
  await links.nth(1).waitFor()
  for (const [key,index] of [["ArrowDown",0],["ArrowDown",1],["ArrowUp",0]]) {
    await page.keyboard.press(key)
    assert.ok(await links.nth(index).evaluate(a=>document.activeElement===a),key)
  }
  await page.keyboard.press("Escape")
  assert.ok(await search.evaluate(button=>document.activeElement===button))
  await page.setViewportSize({width:360,height:760})
  await page.locator("summary").click()
  await page.locator('details a[href="#low-stock"]').click()
  await page.waitForURL("**#low-stock")
  await page.close()
  return examples
}
