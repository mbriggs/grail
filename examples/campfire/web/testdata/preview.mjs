import {messageAction} from "./actions.mjs"
import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, token, fixture] = process.argv.slice(2)
const card = JSON.parse(fixture)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const context = await browser.newContext({viewport:{width:1280,height:844}})
  await context.addCookies([{url, name:"session_token", value:token}])
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  page.on("pageerror", err => console.error(err))
  const photo = await context.request.get(url + "/assets/campfire-icon.png")
  assert.ok(photo.ok())
  await page.route("https://img.example/**", r => r.fulfill({response:photo}))
  await page.route(url + "/unfurl_link", async route => {
    const req = route.request()
    assert.equal(req.method(),"POST")
    assert.ok(req.headers()["x-csrf-token"])
    assert.equal(req.postDataJSON().url,card.url)
    await route.fulfill({json:card})
  })
  await page.goto(url + "/rooms/1")
  const field = page.locator("#composer [contenteditable=true]")
  await field.click()
  await field.evaluate((node, link) => {
    const clipboardData = new DataTransfer()
    clipboardData.setData("text/plain",link)
    node.dispatchEvent(new ClipboardEvent("paste",{bubbles:true,cancelable:true,clipboardData}))
  },card.url)
  const image = field.locator(".og-embed__image img")
  assert.equal(await image.getAttribute("src"),card.image)
  const attrs = await image.evaluate(img => img.getAttributeNames())
  assert.deepEqual(attrs.filter(name => !name.startsWith("data-lexxy-")).sort(),["alt","class","src"])
  await field.press("Control+Enter")
  const post = page.locator("article").filter({hasText:card.title})
  await post.locator(".og-embed__title").waitFor()
  assert.equal(await post.locator(".og-embed__description").textContent(),card.description)
  assert.equal(await post.locator('[dir=auto] a').count(),1)
  await page.reload()
  await field.waitFor()
  await post.locator(".og-embed__image img").evaluate(img => img.decode())
  for (const width of [1280,390]) {
    await page.setViewportSize({width,height:844})
    await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))))
    const box = await post.locator(".og-embed").boundingBox()
    assert.ok(box.x >= 0 && box.x+box.width <= width+1)
    if (process.env.ONCE_CAPTURE) await page.screenshot({path:process.env.ONCE_CAPTURE+"preview-"+width+".png"})
  }
  await messageAction(post, "Reply")
  assert.equal(await field.locator("blockquote").textContent(),card.url)
  assert.equal(await field.locator(".og-embed").count(),0)

  await page.setViewportSize({width:1280,height:844})
  // Open the server-rendered card before Cable reconciles its first page.
  const held = Promise.withResolvers()
  const release = Promise.withResolvers()
  await page.route(url + "/rooms/2/messages", async route => {
    const response = await route.fetch()
    held.resolve()
    await release.promise
    await route.fulfill({response})
  }, {times:1})
  await page.goto(url + "/rooms/2")
  for (const title of ["Trix archive","Lexxy archive","Mixed archive"]) {
    const article = page.locator("article").filter({hasText:title})
    await article.locator(".og-embed__title").waitFor()
    const links = article.locator("[dir=auto] a")
    assert.equal(await links.count(), title === "Mixed archive" ? 2 : 1)
    assert.equal(await article.locator("[dir=auto] .og-embed__title a").count(),1)
    if (title === "Mixed archive") assert.equal(await article.locator(".mention a img").count(),1)
    if (title === "Trix archive") {
      await held.promise
      await article.getByRole("button", {name:"Message options"}).click()
      const menu = article.locator("message-actions:popover-open")
      await menu.waitFor()
      release.resolve()
      await page.locator("[data-stream][data-connected]").waitFor({state:"attached"})
      assert.equal(await menu.count(), 1)
      await menu.getByRole("link", {name:"Edit message", exact:true}).click()
    } else {
      await messageAction(article, "Edit message")
    }
    const edit = page.locator("article lexxy-editor [contenteditable=true]")
    await edit.locator(".og-embed").filter({hasText:title}).waitFor()
    if (title === "Mixed archive") assert.equal(await edit.locator(".mention").textContent(),"<em>Kevin</em>")
    await edit.press("Control+Enter")
    await edit.waitFor({state:"detached"})
    await page.reload()
    if (title === "Mixed archive") assert.equal(await article.locator(".mention").textContent(),"<em>Kevin</em>")
    assert.equal(await article.locator(".og-embed__title a").getAttribute("href"),"https://archive.example/post")
  }
} finally {
  await browser.close()
}
