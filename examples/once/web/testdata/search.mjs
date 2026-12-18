import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url,admin,reader,room] = process.argv.slice(2)
const browser = await chromium.launch({
  channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome",
  ignoreDefaultArgs:["--disable-back-forward-cache"]
})
try {
  const errors = []
  async function visit(token, path) {
    const context = await browser.newContext({locale:"en-US",timezoneId:"America/Toronto"})
    await context.addCookies([{url,name:"session_token",value:token}])
    const page = await context.newPage()
    page.setDefaultTimeout(5000)
    page.on("pageerror", error => errors.push(error))
    await page.goto(url+path)
    return page
  }
  const page = await visit(reader,"/rooms/"+room)
  const plain = await browser.newPage({javaScriptEnabled:false,storageState:await page.context().storageState()})
  await plain.goto(page.url())
  const card = plain.locator("[data-stream] article").first()
  await card.getByRole("button",{name:"Message options"}).click()
  const detail = card.getByRole("link",{name:"View message"})
  const target = await detail.getAttribute("href")
  await detail.click()
  await plain.waitForURL(url+target)
  assert.equal(await plain.getByRole("button",{name:"Message options"}).count(),0)
  await plain.close()
  await page.locator("[data-stream][data-connected]").waitFor()
  const messages = page.locator("[data-stream] article")
  const metadata = article => article.evaluate(node => ({
    avatar: node.querySelector(".message__avatar img").src,
    profile: node.querySelector(".message__avatar").pathname,
    stamp: node.querySelector(".permalink time").dateTime
  }))
  assert.deepEqual(await messages.evaluateAll(rows => rows.slice(0,4).map(row => [
    row.classList.contains("message--first-of-day"),
    row.classList.contains("message--threaded"),
    row.querySelector(".permalink time")?.textContent
  ])), [[true,false,"11:59 PM"],[true,true,"12:00 AM"],[false,true,"12:05 AM"],[false,false,"12:10 AM"]])
  const first = await metadata(messages.first())
  const days = page.locator("[data-stream] .message__day-separator:visible")
  assert.deepEqual(await days.allTextContents(),["January 1, 2030","January 2, 2030"])
  assert.equal(first.profile,"/users/1")
  assert.equal(Date.parse(first.stamp),Date.parse("2030-01-02T04:59:00Z"))
  await messages.first().locator(".message__avatar img").evaluate(img => img.decode())
  for (const width of [390,1280]) {
    await page.setViewportSize({width,height:844})
    await messages.first().scrollIntoViewIfNeeded()
    const single = messages.nth(3)
    const bubble = await single.boundingBox()
    const options = single.getByRole("button",{name:"Message options"})
    const button = await options.boundingBox()
    const author = await single.locator(".message__author").boundingBox()
    // Once's single-line posts measure 69px on mobile and 66px on desktop.
    assert.ok(bubble.height < 75, JSON.stringify(bubble))
    if (width < 640) {
      assert.ok(button.y < author.y+author.height && button.y+button.height > author.y)
    } else {
      assert.ok(button.x >= bubble.x+bubble.width && button.x+button.width <= width)
    }
    assert.equal(await single.getByRole("link",{name:"View message"}).count(),0)
    await options.focus()
    assert.equal(await options.evaluate(el => getComputedStyle(el).opacity),"1")
    await options.press("Enter")
    await single.getByRole("link",{name:"View message"}).waitFor()
    await page.keyboard.press("Escape")
    await single.locator("message-actions").waitFor({state:"hidden"})
    await options.blur()
    if (process.env.ONCE_CAPTURE) await page.screenshot({path:process.env.ONCE_CAPTURE+"authors-"+width+".png"})
  }
  // A Turbo removal can arrive before the matching Cable event.
  await messages.nth(1).evaluate(node => node.remove())
  await messages.nth(1).and(page.locator(".message--first-of-day:not(.message--threaded)")).waitFor()
  assert.deepEqual(await days.allTextContents(),["January 1, 2030","January 2, 2030"])
  const addBoost = article => article.getByRole("link",{name:"Add a boost"})
  const last = messages.last()
  assert.equal(await addBoost(last).count(),0)
  await last.getByRole("button",{name:"Message options"}).click()
  await last.getByRole("button",{name:"Thumbs up"}).click()
  await last.locator(".boost-content").waitFor()
  await addBoost(last).waitFor()
  const field = page.getByRole("searchbox",{name:"Search"})
  const reset = page.getByRole("button",{name:"Clear search field"})
  const posts = page.locator("#search-results article")
  async function checkResults(width) {
    // Once's unthreaded single-line results are about 87 CSS pixels apart.
    const pitch = await posts.evaluateAll(items => items[10].getBoundingClientRect().top - items[9].getBoundingClientRect().top)
    assert.ok(Math.abs(pitch - 87) < 4, "result spacing: " + pitch)
    assert.ok(await reset.isVisible())
    if (process.env.ONCE_CAPTURE) await page.screenshot({path:process.env.ONCE_CAPTURE+"search-"+width+".png"})
  }
  const recent = page.locator("#recent a")
  const clear = page.getByRole("button",{name:"Clear recent searches"})
  await page.getByRole("link",{name:"Search",exact:true}).click()
  await field.waitFor()
  assert.equal(await posts.count(),0)
  await field.fill("salt AND")
  await field.press("Enter")
  await page.waitForURL(url+"/searches?q=salt+AND")
  await posts.last().waitFor()
  assert.equal(await posts.count(),12)
  assert.equal(await addBoost(posts).count(),1)
  assert.equal(await page.getByRole("button",{name:"Message options"}).count(),0)
  assert.deepEqual(await metadata(posts.first()), first)
  assert.equal(await page.locator("#search-results .message--threaded").count(),0)
  assert.equal(await recent.count(),1)
  assert.match(await posts.last().textContent(),/Salt and pepper 11/)
  await page.waitForFunction(() => document.querySelector("#search-results").lastElementChild.getBoundingClientRect().bottom <= document.querySelector("main > form").getBoundingClientRect().top)
  await checkResults(1280)
  const link = posts.last().getByRole("link",{name:/Private/})
  assert.equal(await link.getAttribute("href"),"/rooms/"+room+"/@12")
  assert.ok(await link.locator("time").getAttribute("datetime"))
  await field.press("Escape")
  await page.waitForURL(url+"/searches")
  assert.equal(await field.inputValue(),"")
  assert.equal(await reset.count(),0)
  await page.setViewportSize({width:375,height:720})
  await page.emulateMedia({colorScheme:"dark"})
  await recent.click()
  await posts.last().waitFor()
  assert.equal(await posts.count(),12)
  assert.ok(await posts.last().evaluate(post =>
    getComputedStyle(post.querySelector("message-content")).color === getComputedStyle(post).color))
  assert.equal(await recent.evaluate(el => getComputedStyle(el).backgroundColor),"oklch(0 0 0)")
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth),375)
  await checkResults(375)
  const hit = posts.last()
  const searchURL = page.url()
  const searchField = await field.elementHandle()
  await addBoost(hit).click()
  const boost = hit.getByRole("combobox",{name:"Add a boost"})
  await boost.fill("Nice")
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth),375)
  await boost.press("Enter")
  await hit.locator(".boost-content").filter({hasText:"Nice"}).waitFor()
  assert.equal(page.url(),searchURL)
  assert.ok(await searchField.evaluate(input => input.isConnected))
  for (const label of ["Nice","👍"]) {
    const content = hit.locator(".boost-content").filter({hasText:label})
    await content.click()
    await hit.getByRole("button",{name:"Delete this boost"}).click()
    await content.waitFor({state:"detached"})
  }
  assert.equal(await addBoost(hit).count(),0)
  await page.getByRole("link",{name:"Exit search"}).click()
  await page.waitForURL(url+"/rooms/"+room)
  await page.getByRole("link",{name:"Search",exact:true}).click()
  await recent.click()
  await posts.last().waitFor()
  await reset.click()
  await page.waitForURL(url+"/searches")
  assert.equal(await field.inputValue(),"")
  assert.equal(await reset.count(),0)
  await field.fill("unsubmitted")
  await reset.press("Space")
  await page.waitForFunction(() => document.querySelector("[role=searchbox]").value === "")
  await page.goto(url+"/searches?q="+"zz".repeat(100))
  const countVisible = await page.locator(".search-tools h2").evaluate(node =>
    node.innerText.endsWith("0") && node.scrollWidth <= node.clientWidth)
  assert.ok(countVisible)
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth),375)
  await recent.click()
  await posts.last().waitFor()

  // Open the actual result, then lose access while away from search.
  // Back navigation must not restore the previous private results.
  await link.click()
  await page.waitForURL(url+"/rooms/"+room+"/@12")
  await page.locator("[data-stream][data-connected] #message_12.search-highlight")
    .getByText("Salt and pepper 11",{exact:true}).waitFor()
  const owner = await visit(admin,"/rooms/closeds/"+room+"/edit")
  await owner.locator('input[value="2"][type=checkbox]').uncheck()
  await owner.getByRole("button",{name:"Save room"}).click()
  await owner.waitForURL(url+"/rooms/"+room)
  await page.goBack()
  await page.waitForURL(searchURL)
  await field.waitFor()
  assert.equal(await field.inputValue(),"salt AND")
  assert.equal(await posts.count(),0)
  await page.reload()
  assert.equal(await posts.count(),0)
  assert.equal(await recent.count(),1)
  // requestSubmit() without a button must still ask before clearing history.
  let question
  page.once("dialog", dialog => {
    question = dialog.message()
    return dialog.dismiss()
  })
  await clear.evaluate(button => button.form.requestSubmit())
  assert.equal(question, "Are you sure you want to clear your recent searches?")
  page.once("dialog", d=>d.dismiss())
  await clear.click()
  assert.equal(await recent.count(),1)
  page.once("dialog", d=>d.accept())
  await clear.click()
  await page.waitForURL(url+"/searches")
  assert.equal(await recent.count(),0)
  await page.getByRole("link",{name:"Exit search"}).click()
  await page.waitForURL(url+"/rooms/1")
  await page.locator("[data-stream][data-connected]").waitFor({state:"attached"})
  assert.deepEqual(errors,[])
} finally {
  await browser.close()
}
