import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, token] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const tab = await browser.newPage()
  tab.setDefaultTimeout(5000)
  await tab.context().addCookies([{url,name:"session_token",value:token}])
  const posts = tab.locator("article message-content")
  const field = tab.locator("#composer [contenteditable=true]")
  const history = []
  tab.on("request", request=>{
    if (request.method()==="GET" && new URL(request.url()).pathname==="/rooms/1/messages") history.push(request.url())
  })
  const expected = ["Earlier 119","Earlier 120"]
  // Hold either forward pagination or the initial subscription's snapshot.
  // Neither response should overwrite the latest page after a confirmed send.
  for (const cursor of ["after","around"]) {
    const held = Promise.withResolvers()
    const release = Promise.withResolvers()
    const pattern = "**/messages?"+cursor+"=*"
    await tab.route(pattern,async route=>{
      const response = await route.fetch()
      held.resolve()
      await release.promise
      await route.fulfill({response})
    },{times:1})
    await tab.goto(url+"/rooms/1/@1")
    if (cursor==="after") {
      await tab.locator("[data-connected]").waitFor({state:"attached"})
      await tab.locator("#later").scrollIntoViewIfNeeded()
    }
    await held.promise
    assert.equal(await posts.count(),41)
    const start = history.length
    const text = "Sending during "+cursor
    await field.pressSequentially(text)
    await field.press("Enter")
    await posts.filter({hasText:text}).waitFor()
    const done = tab.waitForResponse(pattern)
    release.resolve()
    await (await done).finished()
    await tab.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))))
    assert.deepEqual(history.slice(start),[url+"/rooms/1/messages"])
    expected.push(text)
    assert.deepEqual((await posts.allTextContents()).slice(-expected.length),expected)
    assert.equal(await posts.filter({hasText:text}).count(),1)
    assert.equal(await tab.locator("[data-pending-message]").count(),0)
    assert.ok(await tab.locator("#later").isHidden())
    assert.ok(await tab.locator("#latest").isHidden())
  }
  const count = history.length
  await field.pressSequentially("Live")
  await field.press("Enter")
  await posts.filter({hasText:"Live"}).waitFor()
  await tab.locator("form[aria-busy=true]").waitFor({state:"detached"})
  assert.equal(history.length,count)
} finally {
  await browser.close()
}
