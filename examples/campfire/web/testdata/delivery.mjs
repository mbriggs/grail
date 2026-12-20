import {openEditor} from "./editor.mjs"
import {cableConnection} from "./connection.mjs"
import {deleteFrom, nextPost, post} from "./actions.mjs"
import assert from "node:assert/strict"
import {launchMedia, request} from "../../testdata/browser.mjs"

const [url, ada, pat] = process.argv.slice(2)
const browser = await launchMedia()
try {
  const {context,tab,field,room,restored,empty} = await openEditor(browser,url,ada)
  await room(2)
  await field.pressSequentially("And this one too")
  await restored("And this one too")
  await room(1)

  // A server error keeps the draft. A successful response must not
  // erase edits made while the submission was in flight.
  const path = "**/rooms/1/messages"
  const literal = "sed 's/a/$&/' and echo $'b' and $$ and $` and $messageTimestamp$ end"
  // This tab's empty composer doesn't mean the shared draft is empty.
  const sibling = await context.newPage()
  const otherField = sibling.locator("#composer [contenteditable=true]")
  const respond = Promise.withResolvers()
  await nextPost(tab, path, async route => {
    await respond.promise
    await route.fulfill({status:503})
  })
  await field.pressSequentially(literal)
  await field.press("Enter")
  try {
    await empty()
    await sibling.goto(url+"/rooms/1")
    await otherField.waitFor()
    assert.equal(await otherField.textContent(),"")
    await otherField.pressSequentially("Newer draft")
    await tab.waitForFunction(() => localStorage.getItem("composer-draft-1-1")?.includes("Newer draft"))
  } finally {
    respond.resolve()
  }
  const failedText = tab.locator(".message--failed .lexxy-content")
  assert.equal(await failedText.textContent(),literal)
  await restored(literal)
  await sibling.reload()
  await otherField.waitFor()
  assert.equal(await otherField.textContent(),"Newer draft")
  await sibling.close()
  await room(1)
  await restored("Newer draft")
  await tab.locator(".message--failed").getByRole("button",{name:"Dismiss"}).click()
  await field.press("ControlOrMeta+a")
  await nextPost(tab, path, route => route.fulfill({status:503}))
  await field.pressSequentially("Keep me")
  await restored("Keep me")
  await field.press("Enter")
  await tab.getByRole("status").filter({hasText:"Could not confirm"}).waitFor()
  await tab.locator(".message--failed .lexxy-content").filter({hasText:"Keep me"}).waitFor()
  await room(1)
  await restored("Keep me")
  await tab.getByRole("status").filter({hasText:"Could not confirm"}).waitFor()
  await tab.locator(".message--failed").getByRole("button",{name:"Dismiss"}).click()
  await restored("Keep me")
  // A correct client ID in a stream for someone else or another room
  // must leave the draft recoverable.
  for (const [roomID,creator] of [[1,2],[2,1]]) {
    await nextPost(tab, path, route => {
      const id = new URLSearchParams(route.request().postData()).get("message[client_message_id]")
      assert.ok(id)
      return route.fulfill({contentType:"text/vnd.turbo-stream.html",body:
        `<turbo-stream action="append" target="messages_room_${roomID}"><template>
          <article id="message_999" data-message-id="999" data-client-message-id="${id}" data-creator="${creator}">
            <div class="message__body"><message-content>Wrong delivery</message-content></div>
          </article>
        </template></turbo-stream>`})
    })
    await field.press("Enter")
    await tab.locator(".message--failed").getByRole("button",{name:"Dismiss"}).click()
    await restored("Keep me")
    assert.equal(await tab.locator('article[data-message-id="999"]').count(),0)
  }
  await room(1)
  await restored("Keep me")
  // Lose the HTTP reply after commit. Cable's next snapshot is the
  // first confirmation. Clear only an untouched automatic recovery.
  for (const [text,draft,revisit,revision] of [
    ["Delivered despite loss",""],
    ["Original before loss","",false,"Revised before reconnect"],
    ["Edited after loss","New work"],
    ["Typed again","Typed again"],
    ["Delivered before return","",true],
    ["Retyped before return","Retyped before return",true]
  ]) {
    await cableConnection(tab,"disconnect")
    let savedID
    await nextPost(tab, path,async route => {
      const response = await route.fetch()
      assert.ok(response.ok())
      if (revision) savedID = (await response.text()).match(/data-message-id="(\d+)"/)[1]
      await route.abort()
    })
    await field.press("ControlOrMeta+a")
    await field.pressSequentially(text)
    await field.press("Enter")
    const failed = tab.locator(".message--failed").filter({hasText:text})
    await failed.waitFor()
    await restored(text)
    // A second editor may submit its own client ID. History must still
    // acknowledge the original POST when this tab reconnects.
    if (revision) {
      const token = await tab.locator("form:has(#composer) [name=authenticity_token]").inputValue()
      const reply = await tab.request.patch(url+"/rooms/1/messages/"+savedID, {
        headers:{"X-CSRF-Token":token, Accept:"text/vnd.turbo-stream.html"},
        form:{"message[body]":revision, "message[client_message_id]":"from-an-edit"}
      })
      assert.equal(reply.status(),200)
    }
    if (draft) {
      await field.press("ControlOrMeta+a")
      await field.pressSequentially(draft)
    }
    if (revisit) await room(1)
    else await cableConnection(tab,"connect")
    await tab.locator("article").getByText(revision || text,{exact:true}).waitFor()
    await failed.waitFor({state:"detached"})
    assert.equal(await field.textContent(),draft)
    await room(1)
    if (draft) await restored(draft)
    else await empty()
  }
  await field.press("ControlOrMeta+a")
  await field.pressSequentially("Keep me")
  let release
  const held = new Promise(resolve => { release = resolve })
  await nextPost(tab, path, async route => {
    const response = await route.fetch()
    await held
    await route.fulfill({response})
  })
  await field.press("Enter")
  try {
    await tab.locator("article").getByText("Keep me").waitFor()
    await field.press("ControlOrMeta+a")
    await field.pressSequentially("Next draft")
  } finally {
    release()
  }
  await tab.waitForFunction(() => !document.querySelector("form[aria-busy=true]"))
  await restored("Next draft")
  assert.equal(await tab.locator("article").filter({hasText:"Keep me"}).count(),1)
  await room(1)
  await restored("Next draft")

  // Hold the first POST before the server receives it. A different
  // member reusing its browser ID must never displace our pending post.
  let resume
  const paused = new Promise(resolve => { resume = resolve })
  await nextPost(tab, path, async route => {
    await paused
    await route.continue()
  })
  const pending = tab.locator("[data-pending-message]")
  await field.press("ControlOrMeta+a")
  await field.pressSequentially(literal)
  await field.press("Enter")
  const peer = await browser.newContext()
  try {
    await pending.waitFor()
    assert.equal(await pending.locator(".message__author").textContent(),"J$Z$ $constructor$")
    assert.equal(await pending.locator(".lexxy-content").textContent(),literal)
    const id = await pending.getAttribute("data-client-message-id")
    await empty()
    await field.pressSequentially("Queued second")
    await field.press("Enter")
    await pending.nth(1).waitFor()
    await peer.addCookies([{url,name:"session_token",value:pat}])
    const second = await peer.newPage()
    await second.goto(url+"/rooms/1")
    await second.locator("#typing[data-ready]").waitFor({state:"attached"})
    const teammate = second.locator("#composer [contenteditable=true]")
    await teammate.pressSequentially("On my way")
    const typing = tab.locator("#typing")
    await typing.filter({hasText:"<em>Kevin</em>"}).waitFor()
    assert.equal(await typing.locator("em").count(),0)
    assert.equal(await second.locator("#typing").textContent(),"")
    await teammate.press("Enter")
    await tab.waitForFunction(() => !document.querySelector("#typing").textContent,null,{timeout:3000})
    await tab.locator("article").getByText("On my way").waitFor()
    const result = await post(second, "Reused ID", id)
    assert.equal(result,200)
    await tab.locator("article").getByText("Reused ID").waitFor()
    assert.equal(await pending.count(),2)
    assert.equal(await tab.locator("article").filter({hasText:"Queued second"}).count(),0)
  } finally {
    resume()
    await peer.close()
  }
  await tab.locator("article").getByText("Queued second").waitFor()
  await pending.waitFor({state:"detached"})
  const last = await tab.locator("article [dir=auto]").allTextContents()
  assert.deepEqual(last.slice(-3),["Reused ID",literal,"Queued second"])
  assert.equal(last.filter(text => text === literal).length,1)

  // A failed submission cannot replace a newer draft. The user can
  // deliberately restore its original formatted content.
  let reject
  const waiting = new Promise(resolve => { reject = resolve })
  await nextPost(tab, path, async route => {
    await waiting
    await route.fulfill({status:503})
  })
  await field.pressSequentially("Lost ~~reply~~ ")
  await field.press("Enter")
  let pendingStrike
  try {
    await pending.waitFor()
    pendingStrike = await pending.locator("s").allTextContents()
    await empty()
    await field.pressSequentially("More recent")
  } finally {
    reject()
  }
  const restore = tab.getByRole("button",{name:"Restore draft"})
  await restore.waitFor()
  assert.deepEqual(pendingStrike,["reply"])
  assert.deepEqual(await pending.locator("s").allTextContents(),["reply"])
  await restored("More recent")
  tab.once("dialog",dialog=>dialog.dismiss())
  await restore.click()
  await restored("More recent")
  tab.once("dialog",dialog=>dialog.accept())
  await restore.click()
  await pending.waitFor({state:"detached"})
  await field.filter({hasText:"Lost reply"}).waitFor()
  await field.press("Enter")
  await tab.locator("article s").getByText("reply",{exact:true}).waitFor()

  // A delayed HTTP confirmation must not resurrect a message removed
  // before the sender reconnected and loaded a newer room snapshot.
  await tab.locator("form[aria-busy=true]").waitFor({state:"detached"})
  await cableConnection(tab,"disconnect")
  const receipt = Promise.withResolvers()
  const releaseReceipt = Promise.withResolvers()
  await nextPost(tab, path, async route => {
    const response = await route.fetch()
    receipt.resolve(await response.text())
    await releaseReceipt.promise
    await route.fulfill({response})
  })
  const gone = "Deleted before receipt"
  let refresh
  await field.pressSequentially(gone)
  await field.press("Enter")
  try {
    await pending.waitFor()
    const html = await Promise.race([receipt.promise,
      new Promise((_, reject) => setTimeout(() => reject(new Error("Missing receipt")),5000))])
    const id = html.match(/data-message-id="(\d+)"/)[1]
    await deleteFrom(tab, context.request, "/rooms/1/messages/"+id)
    await cableConnection(tab,"connect")
    refresh = tab.waitForResponse(response => response.url() === url+"/rooms/1/messages" && response.request().method() === "GET")
  } finally {
    releaseReceipt.resolve()
  }
  await pending.waitFor({state:"detached"})
  assert.equal(await tab.locator("article").filter({hasText:gone}).count(),0)
  assert.ok((await refresh).ok())

  // Leave before either HTTP or Cable acknowledges the send. Recover
  // only unconfirmed text, never replay the POST on navigation.
  for (const committed of [true,false]) {
    const text = committed ? "Already delivered" : "Interrupted send"
    let leave, arrived
    const sent = new Promise(resolve => { arrived = resolve })
    const leaving = new Promise(resolve => { leave = resolve })
    await nextPost(tab, path, async route => {
      if (committed) assert.ok((await route.fetch()).ok())
      arrived()
      await leaving
      await route.abort()
    })
    await cableConnection(tab,"disconnect")
    await field.pressSequentially(text)
    await field.press("Enter")
    try {
      await Promise.race([sent, new Promise((_, reject) => setTimeout(() => reject(new Error("POST never arrived")),5000))])
      await empty()
      await field.pressSequentially("Separate draft")
      await room(2)
      await restored("And this one too")
      assert.equal(await pending.count(),0)
    } finally {
      leave()
    }
    await room(1)
    await restored("Separate draft")
    assert.equal(await tab.locator("article").filter({hasText:text}).count(),Number(committed))
    assert.equal(await pending.count(),Number(!committed))
    if (!committed) {
      tab.once("dialog", dialog => dialog.accept())
      await restore.click()
      await restored(text)
    }
    await field.press("ControlOrMeta+a")
    await field.press("Backspace")
    await empty()
  }

  // A sidebar visit keeps this document's send queue alive. Lose the
  // first request after the switch and let the second one reach room 1.
  const first = Promise.withResolvers()
  await nextPost(tab, path, async route => {
    await first.promise
    await route.abort()
  })
  await field.pressSequentially("Lost on switch")
  await field.press("Enter")
  await pending.waitFor()
  await empty()
  await field.pressSequentially("Queued before switch")
  await field.press("Enter")
  await pending.nth(1).waitFor()
  await tab.locator('#rooms [data-room="2"] a').click()
  await restored("And this one too")
  const queued = tab.waitForResponse(r => r.url().endsWith("/rooms/1/messages") && r.request().method() === "POST")
  first.resolve()
  assert.ok((await queued).ok())
  await restored("And this one too")
  await room(1)
  await empty()
  await tab.locator("article").getByText("Queued before switch",{exact:true}).waitFor()
  assert.equal(await pending.count(),1)
  await pending.getByText("Lost on switch").waitFor()
  await pending.getByRole("button",{name:"Dismiss"}).click()

  // A restored preview has no live editor. Keep the formatting, never
  // activate links or embedded media from the tab's saved draft.
  await tab.evaluate(() => sessionStorage.setItem("outbox-1-1", JSON.stringify([
    ["formatted", '<p><strong class="large"><a href="/rooms/2">See this</a></strong></p>', "See this"],
    ["embedded", '<p><img alt="Photo"></p>', "Photo"],
    ["emoji", "<p>👍👍</p>", "👍👍"]
  ])))
  await room(1)
  const previews = pending.locator(".lexxy-content")
  assert.deepEqual(await previews.allTextContents(),["See this","Photo","👍👍"])
  assert.equal(await previews.locator("strong").textContent(),"See this")
  assert.equal(await previews.locator("a, img, [class]").count(),0)
  assert.equal(await previews.last().getAttribute("data-emoji-only"),"true")
  for (let i = 0; i < 3; i++) await pending.first().getByRole("button",{name:"Dismiss"}).click()

  const touch = await browser.newContext({hasTouch:true,viewport:{width:390,height:844}})
  await touch.addCookies([{url,name:"session_token",value:ada}])
  await touch.addInitScript(() => Object.defineProperty(window,"localStorage",{get(){ throw new Error("Denied") }}))
  const mobile = await touch.newPage()
  mobile.setDefaultTimeout(5000)
  await mobile.goto(url+"/rooms/2")
  await mobile.waitForSelector("[data-connected]",{state:"attached"})
  const input = mobile.locator("#composer [contenteditable=true]")
  await mobile.getByRole("button",{name:"Room menu"}).click()
  await mobile.getByRole("navigation",{name:"Rooms"}).getByText("All Talk").waitFor()
  await mobile.keyboard.press("Escape")
  assert.ok(await mobile.getByRole("navigation",{name:"Rooms"}).isHidden())
  await input.pressSequentially("Touch")
  await input.press("Enter")
  await input.pressSequentially("reply")
  assert.equal(await mobile.locator("article").count(),0)
  await input.filter({hasText:"reply"}).waitFor()
  await mobile.getByRole("button",{name:"Send", exact:true}).click()
  await mobile.locator("article [dir=auto]").getByText("reply",{exact:true}).waitFor()
  assert.equal(await mobile.locator("article").count(),1)
  await touch.close()

  // Feed Action Cable real disconnect frames. Advance the browser clock
  // through the retry window and the longer offline grace period.
  const recovery = await browser.newPage({storageState:await context.storageState()})
  recovery.setDefaultTimeout(5000)
  await recovery.clock.install()
  await recovery.goto(url+"/rooms/1")
  const connected = recovery.locator("[data-connected]")
  await connected.waitFor({state:"attached"})
  const draft = recovery.locator("#composer [contenteditable=true]")
  await draft.click()
  await draft.pressSequentially("Keep this draft")
  assert.equal(await draft.textContent(),"Keep this draft")
  // A second disconnect supersedes both timers from the first.
  await recovery.evaluate(async () => {
    const consumer = await (await import("/assets/turbo.min.js")).cable.getConsumer()
    const room = consumer.subscriptions.subscriptions.find(s => JSON.parse(s.identifier).channel === "RoomMessagesChannel")
    const sidebar = consumer.subscriptions.subscriptions.find(s => JSON.parse(s.identifier).channel === "SidebarChannel")
    sidebar.disconnected({willAttemptReconnect:true})
    room.disconnected({willAttemptReconnect:false})
    sidebar.disconnected({willAttemptReconnect:false})
    room.disconnected({willAttemptReconnect:false})
    await sidebar.connected()
    await room.connected()
  })
  await recovery.clock.fastForward(5500)
  assert.ok(await recovery.locator("#offline").isHidden())
  const drop = async reconnect => {
    await recovery.evaluate(async reconnect => {
      const consumer = await (await import("/assets/turbo.min.js")).cable.getConsumer()
      const data = JSON.stringify({type:"disconnect",reason:"remote",reconnect})
      consumer.connection.webSocket.dispatchEvent(new MessageEvent("message",{data}))
    },reconnect)
    await connected.waitFor({state:"detached"})
  }
  await drop(true)
  await recovery.clock.fastForward(2100)
  await connected.waitFor({state:"attached",timeout:2000})
  assert.equal(await draft.textContent(),"Keep this draft")
  // Browser connectivity can return before the jittered retry fires.
  const online = () => recovery.evaluate(() => dispatchEvent(new Event("online")))
  await drop(true)
  await online()
  await recovery.clock.fastForward(250)
  await connected.waitFor({state:"attached",timeout:2000})
  // Returning to a visible tab can also recover before the one-second retry.
  const show = () => recovery.evaluate(() => document.dispatchEvent(new Event("visibilitychange",{bubbles:true})))
  await recovery.clock.pauseAt(new Date(await recovery.evaluate(() => Date.now()) + 1000))
  await drop(true)
  await show()
  await recovery.clock.runFor(250)
  await connected.waitFor({state:"attached",timeout:2000})
  // A navigation can cancel the sidebar and history together before pagehide.
  // Both failures must use the same disconnect retry, never open another socket.
  const sameSocket = await recovery.evaluate(async () => {
    const consumer = await (await import("/assets/turbo.min.js")).cable.getConsumer()
    const socket = consumer.connection.webSocket
    const subscription = name => consumer.subscriptions.subscriptions.find(s => JSON.parse(s.identifier).channel === name)
    const fetch = window.fetch
    try {
      window.fetch = async () => { throw new TypeError("Load failed") }
      await Promise.all([subscription("SidebarChannel").connected(), subscription("RoomMessagesChannel").connected()])
      return socket === consumer.connection.webSocket
    } finally {
      window.fetch = fetch
    }
  })
  assert.ok(sameSocket)
  await connected.waitFor({state:"detached"})
  await recovery.clock.fastForward(2100)
  await connected.waitFor({state:"attached",timeout:2000})
  assert.equal(await draft.textContent(),"Keep this draft")
  // This time the server closes the socket before the visibility check runs.
  await online()
  await show()
  await drop(false)
  await online()
  await recovery.clock.runFor(3000)
  const monitoring = () => recovery.evaluate(async () => {
    const consumer = await (await import("/assets/turbo.min.js")).cable.getConsumer()
    return consumer.connection.monitor.isRunning()
  })
  assert.equal(await monitoring(),false)
  assert.ok(await recovery.locator("#offline").isHidden())
  await recovery.clock.fastForward(2500)
  assert.ok(await recovery.locator("#offline").isVisible())
  assert.equal(await connected.count(),0)
  assert.equal(await recovery.locator("form:has(#composer)").evaluate(node => node.inert),true)
  await cableConnection(recovery,"connect")
  assert.equal(await recovery.locator("form:has(#composer)").evaluate(node => node.inert),false)
  assert.equal(await draft.textContent(),"Keep this draft")
  // Leaving during backoff must cancel the scheduled retry as well as
  // the online listener. A cached document shouldn't rejoin the room.
  await drop(true)
  await recovery.evaluate(() => dispatchEvent(new PageTransitionEvent("pagehide",{persisted:true})))
  await online()
  await recovery.clock.fastForward(6000)
  assert.equal(await monitoring(),false)
  assert.equal(await connected.count(),0)
  await recovery.close()

  // Leave the open tab's cookies intact, including the stale session token.
  const elsewhere = await request.newContext({storageState:await context.storageState()})
  const remove = path => deleteFrom(tab, elsewhere, path)
  await room(2)
  const activeRoom = tab.locator('#rooms [data-room="2"]')
  await activeRoom.waitFor({state:"attached"})
  // Text and uploads can now reach the server independently. Keep both
  // requests in flight until deletion and the sidebar refresh have finished.
  const bothReady = Promise.withResolvers()
  const roomDeleted = Promise.withResolvers()
  let writes = 0
  const intercept = async route => {
    if (route.request().method() !== "POST") return route.fallback()
    if (++writes === 2) bothReady.resolve()
    await roomDeleted.promise
    await route.continue()
  }
  await tab.route("**/rooms/2/messages", intercept)
  await tab.locator("#files").setInputFiles({name:"note.txt", mimeType:"text/plain", buffer:Buffer.from("note")})
  await field.pressSequentially("Anyone here?")
  await field.press("Enter")
  await bothReady.promise
  await remove("/rooms/2")
  await activeRoom.waitFor({state:"detached"})
  roomDeleted.resolve()
  await tab.locator(".message--failed").getByText("note.txt").waitFor()
  await tab.locator(".message--failed").getByText("Anyone here?").waitFor()
  await tab.unroute("**/rooms/2/messages", intercept)
  assert.equal(writes,2)
  await tab.getByRole("status").filter({hasText:"This room was deleted"}).waitFor()
  assert.equal(new URL(tab.url()).pathname,"/rooms/2")
  assert.equal(await tab.locator("article").count(),0)
  assert.equal(await tab.locator("form:has(#composer)").count(),0)
  await room(1)
  await remove("/session")
  await field.pressSequentially("Still there?")
  await field.press("Enter")
  await tab.waitForURL(target => target.pathname === "/session/new")
  await elsewhere.dispose()
} finally {
  await browser.close()
}
