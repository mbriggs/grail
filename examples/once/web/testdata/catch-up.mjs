import {messageAction} from "./actions.mjs"
import {cableConnection} from "./connection.mjs"
import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, token, second] = process.argv.slice(2)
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

  // The transport can drop while ordinary POSTs still succeed. Deliver a
  // live post between the reconnect query and rendering its response.
  const other = await browser.newPage()
  other.setDefaultTimeout(5000)
  await other.context().addCookies([{url,name:"session_token",value:second}])
  await other.goto(url+"/rooms/1")
  await other.locator("[data-connected]").waitFor({state:"attached"})
  async function send(page, text) {
    const input = page.locator("#composer [contenteditable=true]")
    await input.pressSequentially(text)
    await input.press("Enter")
    await page.locator("article message-content").filter({hasText:text}).waitFor()
  }
  await send(other,"Seen before")
  await send(other,"Newest before")
  const seen = await posts.filter({hasText:"Seen before"}).elementHandle()
  await cableConnection(tab,"disconnect")
  await send(other,"Missed while away")
  assert.equal(await posts.filter({hasText:"Missed while away"}).count(),0)
  await send(tab,"Sent while away")
  await send(tab,"Again while away")
  const socket = tab.waitForEvent("websocket")
  await tab.route(url+"/rooms/1/messages",async route=>{
    const response = await route.fetch()
    const arrival = (await socket).waitForEvent("framereceived",{
      predicate:frame=>String(frame.payload).includes("Live while away")
    })
    await send(other,"Live while away")
    await arrival
    await route.fulfill({response})
  },{times:1})
  await cableConnection(tab,"connect")
  await posts.filter({hasText:"Live while away"}).waitFor()
  assert.deepEqual(await posts.filter({hasText:"while away"}).allTextContents(),
    ["Missed while away","Sent while away","Again while away","Live while away"])
  assert.ok(await seen.evaluate(node=>node.isConnected))

  // Another interruption, this time with an edit next to the kept post.
  await posts.filter({hasText:"Newest before"}).waitFor()
  await cableConnection(tab,"disconnect")
  async function revise(text, replacement) {
    const article = other.locator("article").filter({hasText:text})
    await messageAction(article,"Edit message")
    const edit = other.locator("article lexxy-editor [contenteditable=true]")
    await edit.filter({hasText:text}).waitFor()
    await edit.press("ControlOrMeta+a")
    await edit.pressSequentially(replacement)
    assert.equal(await edit.textContent(),replacement)
    await edit.press("Control+Enter")
  }
  await revise("Newest before","Updated neighbor")
  await other.locator("article message-content").filter({hasText:"Updated neighbor"}).waitFor()
  await send(other,"Missed again")
  await cableConnection(tab,"connect")
  await posts.filter({hasText:"Missed again"}).waitFor()
  assert.equal(await posts.filter({hasText:"Updated neighbor"}).count(),1)
  assert.equal(await posts.filter({hasText:"Newest before"}).count(),0)
  assert.ok(await seen.evaluate(node=>node.isConnected))

  // Keep a live replacement on reconnect, then reconcile a later
  // offline edit to that same post without moving it past newer posts.
  await revise("Updated neighbor","Live revision")
  const live = await posts.filter({hasText:"Live revision"}).elementHandle()
  await cableConnection(tab,"disconnect")
  await cableConnection(tab,"connect")
  assert.ok(await live.evaluate(node=>node.isConnected))
  await cableConnection(tab,"disconnect")
  await revise("Live revision","Offline revision")
  await other.locator("article message-content").filter({hasText:"Offline revision"}).waitFor()
  await cableConnection(tab,"connect")
  assert.deepEqual(await posts.filter({hasText:/revision|Seen before|Missed while away/}).allTextContents(),
    ["Seen before","Offline revision","Missed while away"])
  assert.ok(await seen.evaluate(node=>node.isConnected))

  // Drop a delivery without losing the socket. Move only the visibility
  // event clock so Cable's stale connection monitor cannot mask the gap.
  await field.pressSequentially("Draft on return")
  await tab.evaluate(async () => {
    const consumer = await (await import("/assets/turbo.min.js")).cable.getConsumer()
    const room = consumer.subscriptions.subscriptions.find(s => JSON.parse(s.identifier).channel === "RoomMessagesChannel")
    const receive = room.received
    window.missed = new Promise(resolve => {
      room.received = data => {
        if (!data.includes("While hidden")) return receive(data)
        room.received = receive
        resolve()
      }
    })
    window.visibility = (value, time) => {
      Object.defineProperty(document,"visibilityState",{value,configurable:true})
      const now = Date.now
      Date.now = () => time
      try { document.dispatchEvent(new Event("visibilitychange")) }
      finally { Date.now = now }
    }
    visibility("hidden", 1)
  })
  await send(other,"While hidden")
  await tab.evaluate(() => window.missed)
  const before = history.length
  await tab.evaluate(() => visibility("visible", 60001))
  await send(other,"Still connected")
  await posts.filter({hasText:"Still connected"}).waitFor()
  assert.equal(history.length,before)
  assert.equal(await posts.filter({hasText:"While hidden"}).count(),0)
  const refresh = tab.waitForResponse(url+"/users/me/sidebar")
  await tab.evaluate(() => {
    visibility("hidden", 70000)
    visibility("visible", 130001)
  })
  await Promise.all([refresh, posts.filter({hasText:"While hidden"}).waitFor()])
  const pages = history.slice(before)
  assert.equal(pages[0],url+"/rooms/1/messages")
  assert.ok(pages.slice(1).every(address => new URL(address).searchParams.has("before")))
  assert.deepEqual((await posts.allTextContents()).slice(-2),["While hidden","Still connected"])
  assert.equal(await field.textContent(),"Draft on return")
  assert.ok(await seen.evaluate(node=>node.isConnected))

  // Keep the reader's place when an earlier post grows or disappears.
  // Exercise both native scroll anchoring and browsers without it.
  for (const width of [390,1280]) {
    await tab.setViewportSize({width,height:844})
    await field.press("ControlOrMeta+a")
    await send(tab,"Separator "+width)
    const text = "First in group "+width
    await send(other,text)
    await send(other,"Reading "+width)
    const reading = posts.filter({hasText:"Reading "+width})
    const offset = () => reading.evaluate(node => node.getBoundingClientRect().top)
    await reading.waitFor()
    // Leave room below the reader so scroll clamping cannot hide a jump.
    const later = Array.from({length:12}, (_,i) => "Later "+width+" "+i)
    for (const line of later) await send(other,line)
    const below = later.at(-1)
    await posts.filter({hasText:below}).waitFor()
    await tab.evaluate(() => {
      document.documentElement.style.overflowAnchor = innerWidth < 500 ? "none" : "auto"
    })
    await reading.evaluate(node => node.scrollIntoView({block:"center"}))
    const article = other.locator("article").filter({hasText:text})
    const target = tab.locator("article").filter({hasText:text})
    const top = await offset()
    const stable = async change => {
      const delta = await offset() - top
      assert.ok(Math.abs(delta) < 2, change+" shifted the reader by "+delta+"px at "+width)
    }
    await revise(text,text+" expanded".repeat(15))
    await target.filter({hasText:"expanded"}).waitFor()
    await stable("edit")
    await article.getByRole("button",{name:"Message options"}).click()
    await article.getByRole("button",{name:"Thumbs up"}).click()
    await target.locator(".boost-content").waitFor()
    await stable("boost")
    await messageAction(article,"Edit message")
    other.once("dialog",dialog => dialog.accept())
    await other.getByRole("button",{name:"Delete message"}).click()
    await target.waitFor({state:"detached"})
    await stable("deletion")
    assert.ok(await posts.filter({hasText:below}).evaluate(node => node.getBoundingClientRect().top >= innerHeight))
    await revise(below,below+" beneath".repeat(15))
    await posts.filter({hasText:below+" beneath"}).waitFor()
    await stable("edit below the viewport")
  }
} finally {
  await browser.close()
}
