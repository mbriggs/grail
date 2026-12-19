import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"

const [url,token,worker,archive] = process.argv.slice(2)
const browser = await launch()
try {
  const context = await browser.newContext({
    viewport:{width:390,height:844},
    ...(process.env.ONCE_CAPTURE && {colorScheme:"dark",reducedMotion:"reduce"})
  })
  await context.addCookies([{url,name:"session_token",value:token}])
  const page = await context.newPage()
  page.setDefaultTimeout(8500)
  const errors = []
  page.on("pageerror", error => errors.push(error))
  const path = url + "/account/imports"
  const panel = async (state, heading, help) => {
    const title = page.getByRole("heading",{level:1})
    await title.waitFor()
    assert.equal(await title.innerText(),heading)
    for (const width of [390,1280]) {
      await page.setViewportSize({width,height:844})
      const box = await page.locator(".panel").boundingBox()
      assert.ok(Math.abs(box.x*2 + box.width - width) < 2)
      // The desktop panel is 50ch in the system font. Mobile uses the viewport.
      if (width === 390) assert.equal(box.width,width)
      else assert.ok(box.width >= 400 && box.width <= 600, JSON.stringify(box))
      assert.equal(await page.locator("#app-logo").isVisible(),width === 1280)
      if (process.env.ONCE_CAPTURE) {
        await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
        await page.screenshot({path:process.env.ONCE_CAPTURE+state+"-"+width+".png",fullPage:true})
      }
    }
    await page.setViewportSize({width:390,height:844})
    await page.locator("summary[aria-label=Translate]").click()
    const menu = page.locator("details[open]")
    assert.deepEqual(await menu.locator("dd").evaluateAll(rows => rows.map(row => row.lang)),["en","es","fr","hi","de","pt-BR","ja"])
    assert.match(await menu.locator("dd[lang=en]").innerText(),help)
    const box = await menu.locator(".language-list-menu").boundingBox()
    assert.ok(box.x >= 0 && box.x + box.width <= 390)
    await page.keyboard.press("Escape")
    await menu.waitFor({state:"hidden"})
  }
  const choose = async data => {
    await page.locator("#import button[hidden]").waitFor({state:"attached"})
    await page.locator("#import input[type=file]").setInputFiles({
      name:"history.json",mimeType:"application/json",buffer:Buffer.from(data)
    })
  }
  const poll = async () => assert.equal((await context.request.post(worker)).status(),200)
  await page.goto(url + "/account/edit")
  await page.getByText("Import from Slack or Discord").click()
  await page.waitForURL(path + "/new")
  assert.equal(await page.locator("h1 a").getAttribute("href"),"/account/edit")
  await panel("new","Bring your past conversations",/Slack or Discord/)
  await page.route(path, route => route.fulfill({status:503}), {times:1})
  await choose("bad")
  await page.getByText(/Upload failed/).waitFor()
  await choose("bad")
  await page.waitForURL(path + "/1")
  await page.getByText(/Reading the export/).waitFor()
  await page.locator("[role=status][data-connected]").waitFor()
  await panel("reading","Bringing your conversations over",/All Talk/)
  await poll()
  await page.locator("p").filter({hasText:/isn't a Slack or Discord export/}).waitFor()
  await panel("stopped","The import stopped",/isn't a Slack or Discord export/)
  const observer = await context.newPage()
  observer.setDefaultTimeout(5000)
  observer.on("pageerror", error => errors.push(error))
  await observer.goto(path + "/1")
  await observer.getByRole("button",{name:"Try again"}).waitFor()
  const stopped = observer.locator('[data-import-status="unreadable"][data-connected]')
  await stopped.waitFor()
  // A stopped import has no refresh timer. Restoring it from browser
  // history must pick up retries from another administrator.
  await observer.evaluate(() => dispatchEvent(new PageTransitionEvent("pagehide",{persisted:true})))
  await stopped.waitFor({state:"detached"})
  await observer.evaluate(() => dispatchEvent(new PageTransitionEvent("pageshow",{persisted:true})))
  await stopped.waitFor()
  // Deliver the broadcast to both tabs before releasing the retry's
  // redirect. The submitting tab must not reload over its form response.
  const retry = path + "/1/retry"
  const network = await context.newCDPSession(page)
  await network.send("Fetch.enable",{patterns:[{urlPattern:retry,requestStage:"Response"}]})
  const paused = new Promise(resolve => network.once("Fetch.requestPaused",resolve))
  const navigation = page.waitForRequest(req => req.isNavigationRequest() && req.url() === path + "/1")
  const click = page.getByRole("button",{name:"Try again"}).click()
  const {requestId,responseStatusCode} = await paused
  assert.equal(responseStatusCode,302)
  await observer.locator('[data-import-status="running"][data-connected]').waitFor()
  await network.send("Fetch.continueRequest",{requestId})
  await click
  await network.detach()
  assert.equal((await navigation).redirectedFrom()?.url(),retry)
  await page.getByText(/Reading the export/).waitFor()
  await page.locator("[role=status][data-connected]").waitFor()
  await observer.locator('[data-import-status="running"][data-connected]').waitFor()
  await observer.getByText(/Reading the export/).waitFor()
  await poll()
  await observer.getByRole("button",{name:"Try again"}).waitFor()
  await observer.close()
  await page.getByText("Try another export").click()
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),true)
  await choose(JSON.stringify({channel:{id:"100",name:"Workshop"},messages:[
    {id:"27",author:{id:"8",name:"Lee"},timestamp:"2024-03-01T09:01:00Z",content:"Shipped today"},
    {id:"28",author:{id:"8",name:"Lee"},timestamp:"2024-03-01T09:02:00Z",content:"Follow up",reference:{messageId:"27"}}
  ]}))
  await page.waitForURL(path + "/2")
  await page.locator("[role=status][data-connected]").waitFor()
  await poll()
  await page.waitForURL(url + "/rooms/1")
  await page.goto(url + "/rooms/3")
  const post = page.locator(".message").filter({hasText:"Shipped today",hasNot:page.locator("cite")})
  await post.getByText("Shipped today",{exact:true}).waitFor()
  const original = await post.getAttribute("data-message-id")
  const citation = page.locator("message-content cite a")
  assert.equal(await citation.getAttribute("href"),"/rooms/3/@"+original)
  await citation.click()
  await page.waitForURL(url + "/rooms/3/@" + original)
  await page.locator("#message_" + original).waitFor()
  await page.goto(url + "/account/users")
  await page.getByRole("link",{name:"Lee",exact:true}).click()
  const link = await page.locator("#session_transfer_url").inputValue()
  const guest = await browser.newPage()
  guest.on("pageerror", error => errors.push(error))
  guest.setDefaultTimeout(8500)
  await guest.goto(link,{waitUntil:"commit"})
  await guest.waitForURL(url + "/rooms/*")
  await guest.getByRole("link",{name:"Edit profile"}).click()
  assert.equal(await guest.getByLabel("Name",{exact:true}).inputValue(),"Lee")
  assert.equal(await guest.getByLabel("Email address").inputValue(),"")
  await guest.getByLabel("Bio").fill("\nFrom Discord")
  await guest.getByRole("button",{name:"Save profile"}).click()
  await guest.getByRole("status").filter({hasText:"✓"}).waitFor()
  await guest.reload()
  assert.equal(await guest.getByLabel("Bio").inputValue(),"\nFrom Discord")
  await page.goto(path + "/new")
  await page.locator("#import button[hidden]").waitFor({state:"attached"})
  await page.locator("#import input[type=file]").setInputFiles(archive)
  await page.waitForURL(path + "/3")
  await page.locator("[role=status][data-connected]").waitFor()
  await poll()
  await page.waitForURL(url + "/rooms/1")
  await page.getByRole("button",{name:"Room menu"}).click()
  await page.getByRole("link",{name:"general",exact:true}).click()
  await page.getByText(/snake_case_names/).first().waitFor()
  assert.deepEqual(await page.locator(".message__author").allTextContents(),["Mira Lund","Otto","Otto","CI","Otto"])
  const attachment = await page.locator(".message-file").getAttribute("href")
  assert.equal(await (await context.request.get(url + attachment)).text(),"Ship it")
  assert.deepEqual(errors,[])
} finally {
  await browser.close()
}
