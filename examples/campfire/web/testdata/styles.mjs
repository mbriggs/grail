import assert from "node:assert/strict"
import {unintendedSaves} from "./actions.mjs"
import {launch} from "../../testdata/browser.mjs"

const [url,admin] = process.argv.slice(2)
const browser = await launch()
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
  for (const [width,height] of [[1280,844],[375,720]]) {
    await page.setViewportSize({width,height})
    await page.emulateMedia({colorScheme:width===375?"dark":"light"})
    await page.evaluate(async () => {
      await document.fonts.ready
      await new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)))
    })
    if (process.env.ONCE_CAPTURE) await page.screenshot({animations:"disabled",path:process.env.ONCE_CAPTURE+"styles-"+width+".png"})
    const box = await input.boundingBox()
    assert.ok(box.x >= 0 && box.x+box.width <= width && box.height >= 300)
    const submit = await save.boundingBox()
    assert.ok(submit.y >= box.y+box.height && submit.y+submit.height <= height)
  }
  await page.getByLabel("Translate").click()
  await page.getByText(/Ajoutez des styles CSS/).waitFor()
  await page.getByLabel("Translate").click()
  const saveCSS = async (value,shortcut) => {
    await input.fill(value)
    await Promise.all([page.waitForNavigation(), shortcut ? input.press(shortcut) : save.click()])
    assert.equal(await input.inputValue(),value)
    assert.equal(await page.getByRole("status").textContent(),"✓")
    assert.equal(await page.locator("#injected").count(),0)
  }
  assert.equal(await link.count(),0)
  assert.deepEqual(await unintendedSaves(input),[])
  await saveCSS('body { outline-color: rgb(1, 2, 3); } </style></textarea><h1 id="injected">Injected</h1>',"Control+Enter")
  const first = await link.getAttribute("href")
  assert.equal(await page.evaluate(()=>getComputedStyle(document.body).outlineColor),"rgb(1, 2, 3)")
  await saveCSS("\n\nbody { outline-color: rgb(4, 5, 6); line-height: 27px; }","Meta+Enter")
  assert.notEqual(await link.getAttribute("href"),first)
  assert.equal(await page.evaluate(()=>getComputedStyle(document.body).outlineColor),"rgb(4, 5, 6)")
  const room = await context.newPage()
  await room.goto(url+"/rooms/1")
  const lineHeight = () => room.evaluate(() => getComputedStyle(document.body).lineHeight)
  assert.equal(await lineHeight(),"27px")
  await room.getByRole("link",{name:"Search",exact:true}).click()
  await room.getByRole("searchbox").waitFor()
  assert.equal(await lineHeight(),"27px")
  await room.close()
  await saveCSS("")
  assert.equal(await link.count(),0)
  await page.getByRole("link",{name:"Back",exact:true}).click()
  await page.waitForURL("**/account/edit")
} finally {
  await browser.close()
}
