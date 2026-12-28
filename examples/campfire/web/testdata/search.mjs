import {deleteFrom} from "./actions.mjs"
import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"

const [url,admin,reader,room] = process.argv.slice(2)
const browser = await launch({
  ignoreDefaultArgs:["--disable-back-forward-cache"]
})
try {
  const errors = []
  // Chrome drops the fade between two pages if the new one is already visible.
  const skipped = "Transition was aborted because of invalid state. Page already revealed"
  async function visit(token, path) {
    const context = await browser.newContext({locale:"en-US",timezoneId:"America/Toronto"})
    await context.addCookies([{url,name:"session_token",value:token}])
    const page = await context.newPage()
    page.setDefaultTimeout(5000)
    page.on("pageerror", error => { if (error.message !== skipped) errors.push(error) })
    await page.goto(url+path)
    return page
  }
  const page = await visit(reader,"/rooms/"+room)
  for (const width of [639,640,1280]) {
    await page.setViewportSize({width,height:844})
    assert.equal(await page.locator("#menu-toggle").isVisible(),width<640)
    assert.equal(await page.locator("#room-menu").isVisible(),width>=640)
  }
  const plain = await browser.newPage({javaScriptEnabled:false,storageState:await page.context().storageState()})
  await plain.goto(page.url())
  const card = plain.locator("[data-stream] article").first()
  await card.getByRole("button",{name:"Message options"}).click()
  const detail = card.getByRole("link",{name:"View message"})
  const target = await detail.getAttribute("href")
  const permalink = await card.locator(".permalink").getAttribute("href")
  await detail.click()
  await plain.waitForURL(url+target)
  assert.equal(await plain.getByRole("button",{name:"Message options"}).count(),0)
  const back = plain.getByRole("link",{name:"Back to room"})
  for (const width of [375,1280]) {
    await plain.setViewportSize({width,height:720})
    const article = plain.locator("article")
    await article.locator(".message__avatar img").evaluate(img=>img.decode())
    assert.ok(await article.isVisible())
    assert.equal(await plain.evaluate(()=>document.documentElement.scrollWidth),width)
    if (process.env.ONCE_CAPTURE) await plain.screenshot({path:process.env.ONCE_CAPTURE+"single-"+width+".png"})
  }
  assert.equal(await back.getAttribute("href"),permalink)
  await back.click()
  await plain.waitForURL(url+permalink)
  assert.equal(await plain.locator("[data-stream]").getAttribute("data-anchor"),permalink.split("@").at(-1))
  // A bookmarked query must survive HTML parsing and clear without scripts.
  const term = 'salt ?&+#"</AND>'
  await plain.goto(url+"/searches?q="+encodeURIComponent(term))
  const plainField = plain.getByRole("searchbox")
  assert.equal(await plainField.inputValue(),term)
  assert.equal(await plain.locator("#search-results article").count(),12)
  const bookmark = plain.url()
  await plain.locator("#search-results .message__avatar").first().click()
  await plain.waitForURL(url+"/users/1")
  await plain.getByRole("link",{name:"Back",exact:true}).click()
  await plain.waitForURL(bookmark)
  assert.equal(await plainField.inputValue(),term)
  assert.equal(await plain.locator("#search-results article").count(),12)
  await plain.getByRole("button",{name:"Clear search field"}).click()
  assert.equal(await plainField.inputValue(),"")
  assert.equal(await plain.locator("#search-results article").count(),0)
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
  // Both people see the same two signed mentions. Only the reader's own
  // mention gets the highlight, even on an unthreaded search card.
  const readerTitle = '<em>Kevin</em> – Tools & "support"'
  async function checkMentions(cards, index) {
    const mine = cards.nth(index)
    const other = cards.nth(index === 8 ? 7 : 8)
    assert.equal(await cards.locator(".mention").count(),2)
    for (const [i,user] of [[7,1],[8,2]]) {
      const avatar = cards.nth(i).locator(".mention a")
      assert.equal(await avatar.getAttribute("href"),"/users/"+user)
      assert.equal(await avatar.getAttribute("title"), user === 1 ? "Ada" : readerTitle)
      await avatar.locator("img").evaluate(img => img.decode())
      const aligned = await avatar.evaluate(link => {
        const name = document.createRange()
        name.selectNodeContents(link.nextSibling)
        const first = name.getClientRects()[0]
        const portrait = link.querySelector("img").getBoundingClientRect()
        return portrait.bottom > first.top && portrait.top < first.bottom
      })
      assert.ok(aligned, "portrait wrapped separately from the name")
    }
    const color = card => card.evaluate(node => getComputedStyle(node).backgroundColor)
    assert.notEqual(await color(mine),await color(other))
    assert.equal(await color(other),await color(cards.nth(6)))
  }
  await checkMentions(messages,8)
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
  // Once flips the menu above the last message when space runs out.
  const options = last.getByRole("button",{name:"Message options"})
  const menu = last.locator(".message__actions-menu")
  for (const [width,height] of [[320,568],[667,320],[1280,844]]) {
    await page.setViewportSize({width,height})
    await last.evaluate(node => node.scrollIntoView({block:"end"}))
    await options.click()
    await menu.waitFor()
    const bounds = await menu.boundingBox()
    assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= width &&
      bounds.y >= 0 && bounds.y + bounds.height <= height, JSON.stringify({width,height,bounds}))
    // The options button must remain reachable to dismiss the menu.
    await options.click()
    await menu.waitFor({state:"hidden"})
  }
  await options.click()
  await last.getByRole("button",{name:"Thumbs up"}).click()
  await last.locator(".boost-content").waitFor()
  assert.equal(await last.locator(".boost > a").getAttribute("title"),readerTitle)
  await addBoost(last).waitFor()
  const field = page.getByRole("searchbox",{name:"Search"})
  const reset = page.getByRole("button",{name:"Clear search field"})
  const posts = page.locator("#search-results article")
  async function checkHeading(article, own) {
    const label = article.locator(".permalink span")
    const author = article.locator(".message__author")
    await article.getByRole("link",{name:/Private( planning){14}/}).waitFor()
    const arrow = await article.locator(".permalink").evaluate(link => getComputedStyle(link,"::before").content)
    assert.equal(arrow, JSON.stringify(own ? "←" : "→"))
    assert.ok(await author.evaluate(node => node.scrollWidth <= node.clientWidth), "short author stays readable")
    const room = await label.boundingBox()
    const name = await author.boundingBox()
    assert.equal(room.x < name.x, own, "room label belongs on the far side of the author")
    assert.ok(room.height < 30 && Math.abs(room.y - name.y) < 4, "single-line search heading")
  }
  async function checkResults(width) {
    await checkHeading(posts.first(),false)
    await checkMentions(posts,8)
    // Once's unthreaded single-line results are about 87 CSS pixels apart.
    const pitch = await posts.evaluateAll(items => items[10].getBoundingClientRect().top - items[9].getBoundingClientRect().top)
    assert.ok(Math.abs(pitch - 87) < 4, "result spacing: " + pitch)
    assert.ok(await reset.isVisible())
    if (process.env.ONCE_CAPTURE) await page.screenshot({animations:"disabled",path:process.env.ONCE_CAPTURE+"search-"+width+".png"})
  }
  const recent = page.locator("#recent a")
  const clear = page.getByRole("button",{name:"Clear recent searches"})
  const exit = page.getByRole("link",{name:"Exit search"})
  async function resizeSearch(width,height) {
    // Turbo can replace the form before the browser finishes animating it.
    // Resizing mid-transition aborts the animation and rejects its promise.
    await page.evaluate(() => document.activeViewTransition?.finished)
    await page.setViewportSize({width,height})
  }
  async function checkEmpty(width,height) {
    await resizeSearch(width,height)
    await page.emulateMedia({colorScheme:width===375 ? "dark" : "light"})
    await page.goto(url+"/searches?q=unmatchedword")
    const icon = page.locator("#search-results img")
    await icon.evaluate(img => img.decode())
    const box = await icon.boundingBox()
    assert.ok(Math.abs(box.width - width*.3) < 1)
    assert.ok(Math.abs(box.x + box.width/2 - width*(width===375 ? .5 : .395)) < 1)
    assert.ok(Math.abs(box.y + box.height/2 - height/2) < 1)
    assert.equal(await page.locator("#app-logo").isVisible(),width===1280)
    assert.equal(await icon.getAttribute("alt"),"No messages found")
    assert.equal(await exit.getAttribute("href"),"/rooms/"+room)
    if (process.env.ONCE_CAPTURE) await page.screenshot({path:process.env.ONCE_CAPTURE+"empty-"+width+".png"})
  }
  await page.getByRole("link",{name:"Search",exact:true}).click()
  await field.waitFor()
  assert.equal(await posts.count(),0)
  assert.equal(await page.locator("#search-results img").getAttribute("alt"),"Search messages")
  await field.fill("salt AND")
  await field.press("Enter")
  await page.waitForURL(url+"/searches?q=salt+AND")
  // The search field follows the entire result list in the response.
  await posts.last().waitFor()
  await field.waitFor()
  assert.equal(await posts.count(),12)
  assert.equal(await addBoost(posts).count(),1)
  assert.equal(await page.getByRole("button",{name:"Message options"}).count(),0)
  assert.deepEqual(await metadata(posts.first()), first)
  assert.equal(await page.locator("#search-results .message--threaded").count(),0)
  assert.equal(await recent.count(),1)
  assert.match(await posts.last().textContent(),/Salt and pepper 11/)
  await page.waitForFunction(() => document.querySelector("#search-results").lastElementChild.getBoundingClientRect().bottom <= document.querySelector("main > form").getBoundingClientRect().top)
  await checkResults(1280)
  const author = await visit(admin,"/searches")
  const authorField = author.getByRole("searchbox")
  const submit = async () => {
    await Promise.all([author.waitForNavigation(), authorField.press("Enter")])
  }
  for (let i = 1; i <= 12; i++) {
    await authorField.fill("Planning meeting for project-" + i)
    await submit()
    assert.equal(await authorField.inputValue(),"Planning meeting for project " + i)
  }
  await author.goto(url+"/searches?q=pepper")
  await author.emulateMedia({reducedMotion:"reduce"})
  const authorPosts = author.locator("#search-results article")
  const history = author.locator("#recent a")
  const expected = Array.from({length:10}, (_,i) => "“Planning meeting for project " + (12-i) + "”")
  assert.deepEqual(await history.allTextContents(),expected)
  assert.equal(await history.last().getAttribute("title"),"Planning meeting for project 3")
  const hint = author.locator(".search-input > img")
  await checkMentions(authorPosts,7)
  await checkHeading(authorPosts.first(),true)
  assert.equal(await authorPosts.nth(7).evaluate(card => getComputedStyle(card).animationName),"none")
  for (const width of [375,639,640,1280]) {
    await author.setViewportSize({width,height:width===375 ? 720 : 844})
    await checkHeading(authorPosts.first(),true)
    assert.equal(await author.locator("#app-logo").isVisible(),width>=640)
    assert.equal(await author.locator("#recent").evaluate(el=>getComputedStyle(el).flexDirection),width<640?"row":"column")
    await author.getByRole("searchbox").focus()
    assert.equal(await hint.isVisible(),width>=640)
    if (process.env.ONCE_CAPTURE) await author.screenshot({animations:"disabled",path:process.env.ONCE_CAPTURE+"heading-"+width+".png"})
    await history.first().focus()
    await author.keyboard.press("Shift+Tab")
    const skip = author.getByRole("link",{name:"Skip to main content"})
    assert.ok(await skip.evaluate(link => link === document.activeElement && link.getBoundingClientRect().left >= 0))
    await author.keyboard.press("Enter")
    await author.keyboard.press("Tab")
    assert.ok(await authorPosts.first().evaluate(card => card.contains(document.activeElement)))
    await history.first().focus()
    for (let i = 0; i < 10; i++) await author.keyboard.press("Tab")
    const broom = author.getByRole("button",{name:"Clear recent searches"})
    assert.ok(await broom.evaluate(el => el === document.activeElement && el.matches(":focus-visible")))
    assert.ok(await hint.isVisible(),"restore the search hint after tabbing away")
    const bounds = await broom.boundingBox()
    assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= width && bounds.y >= 0 &&
      bounds.y + bounds.height <= author.viewportSize().height, "clear history stays on screen at " + width)
    assert.equal(await author.evaluate(() => document.documentElement.scrollWidth),width)
    if (process.env.ONCE_CAPTURE) await author.screenshot({animations:"disabled",path:process.env.ONCE_CAPTURE+"recent-"+width+".png"})
  }
  // Following a link is a read. Only submitting the same term promotes it.
  await history.nth(7).click()
  await author.waitForURL(/project(%20|\+)5$/)
  assert.equal(await authorField.inputValue(),"Planning meeting for project 5")
  assert.deepEqual(await history.allTextContents(),expected)
  await submit()
  expected.unshift(...expected.splice(7,1))
  assert.deepEqual(await history.allTextContents(),expected)
  await author.close()
  const link = posts.last().getByRole("link",{name:/Private/})
  assert.equal(await link.getAttribute("href"),"/rooms/"+room+"/@12")
  assert.ok(await link.locator("time").getAttribute("datetime"))
  await field.press("Escape")
  await page.waitForURL(url+"/searches")
  assert.equal(await field.inputValue(),"")
  assert.equal(await reset.count(),0)
  await resizeSearch(375,720)
  await page.emulateMedia({colorScheme:"dark"})
  await recent.click()
  await posts.last().waitFor()
  await field.waitFor()
  assert.equal(await posts.count(),12)
  assert.ok(await posts.last().evaluate(post =>
    getComputedStyle(post.querySelector("message-content")).color === getComputedStyle(post).color))
  assert.equal(await recent.evaluate(el => getComputedStyle(el).backgroundColor),"oklch(0 0 0)")
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth),375)
  await checkResults(375)
  const hit = posts.last()
  assert.equal(await hit.locator(".boost > a").getAttribute("title"),readerTitle)
  const searchURL = page.url()
  const searchField = await field.elementHandle()
  await addBoost(hit).click()
  const boost = hit.getByRole("combobox",{name:"Add a boost"})
  assert.equal(await hit.locator(".boost-form a[href='/users/2']").getAttribute("title"),readerTitle)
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
  // Visiting another room in a second tab must not change this page's exit.
  const other = await page.context().newPage()
  await other.goto(url+"/rooms/1")
  await other.close()
  await exit.click()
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
  await checkEmpty(1280,844)
  await checkEmpty(375,720)
  const longQuery = "é".repeat(512) + "x"
  await page.goto(url+"/searches?q="+encodeURIComponent(longQuery))
  assert.equal(await field.inputValue(),longQuery)
  assert.ok(await field.evaluate(node => node.checkValidity()))
  const countVisible = await page.locator(".search-tools h2").evaluate(node =>
    node.innerText.endsWith("0") && node.scrollWidth <= node.clientWidth)
  assert.ok(countVisible)
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth),375)
  await recent.click()
  await posts.last().waitFor()

  // Delete a mention while the reader still has its result. A stale
  // permalink should open the latest page without selecting another post.
  const writer = await visit(admin,"/rooms/"+room)
  await deleteFrom(writer,writer.request,"/rooms/"+room+"/messages/9")
  await writer.close()
  await posts.nth(8).locator(".permalink").click()
  await page.waitForURL(url+"/rooms/"+room+"/@9")
  const stream = page.locator("[data-stream][data-connected]")
  await stream.locator("#message_12").waitFor()
  assert.equal(await stream.locator("#message_9, .search-highlight, .message--mentioned").count(),0)
  await page.goBack()
  await page.waitForURL(searchURL)
  await posts.last().waitFor()
  await field.waitFor()
  assert.equal(await posts.count(),11)
  assert.equal(await posts.locator(".message--mentioned").count(),0)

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
  await field.fill("。。。")
  await field.press("Enter")
  await page.waitForURL(url+"/searches?q=+++")
  assert.equal(await field.inputValue(),"   ")
  assert.equal(await recent.textContent(),"“   ”")
  assert.equal(await page.locator(".search-tools h2").count(),0)
  assert.equal(await posts.count(),0)
  assert.equal(await exit.getAttribute("href"),"/rooms/1")
  await exit.click()
  await page.waitForURL(url+"/rooms/1")
  await page.locator("[data-stream][data-connected]").waitFor({state:"attached"})
  assert.deepEqual(errors,[])
} finally {
  await browser.close()
}
