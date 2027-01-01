import {cableConnection} from "./connection.mjs"
import {deleteFrom, messageAction, post, readers, replace} from "./actions.mjs"
import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"

const browser = await launch()
try {
  const [url, ada, member] = process.argv.slice(2)
  const {page,other} = await readers(browser,url,ada,member)
  // Once's catching_up_test.rb misses 45 posts, more than one page.
  // Hold the module until after the initial HTML but before subscribing.
  await post(page, "Anchor")
  await other.getByText("Anchor",{exact:true}).waitFor()
  let resume
  const held = new Promise(resolve => { resume = resolve })
  let pause
  const paused = new Promise(resolve => { pause = resolve })
  await other.route("**/assets/room.js",async route => {
    pause()
    await held
    await route.continue()
  },{times:1})
  const loading = other.reload({timeout:15000})
  await paused
  try {
    for (let i=0;i<45;i++) await post(page, "Missed " + i)
    // Once inserts a stale copy of the 43rd message before catch-up.
    // Use the actual server ID and ensure the refresh replaces its contents.
    const early = await page.locator("article").filter({hasText:"Missed 42"}).getAttribute("id")
    await other.locator("#messages_room_1").evaluate((timeline,id) => {
      const copy = document.createElement("article")
      copy.id = id
      copy.dataset.messageId = id.slice("message_".length)
      copy.textContent = "Early copy"
      timeline.append(copy)
    }, early)
  } finally {
    resume()
  }
  await loading
  await other.waitForSelector("[data-connected]",{state:"attached"})
  const actual = await other.locator("article [dir=auto]").allTextContents()
  assert.deepEqual(actual,["Anchor", ...Array.from({length:45},(_,i)=>"Missed " + i)])
  assert.equal(await other.locator("article").count(), actual.length)
  assert.equal(await other.getByText("Early copy").count(), 0)
  // Follow the oldest message into a window which still has a gap.
  const opening = other.waitForEvent("websocket")
  await other.locator("article").first().locator(".permalink").click()
  await other.waitForSelector("[data-connected]",{state:"attached"})
  await other.locator("article.search-highlight").getByText("Anchor").waitFor()
  assert.equal(await other.locator("article").count(),41)
  const arrival = (await opening).waitForEvent("framereceived", {
    predicate: frame => String(frame.payload).includes("Held until the gap closes")
  })
  await post(page, "Original while held")
  await messageAction(page.locator("article").filter({hasText:"Original while held"}), "Edit message")
  const editing = page.locator("article lexxy-editor [contenteditable=true]")
  await editing.filter({hasText:"Original while held"}).waitFor()
  await replace(editing, "Edited while held")
  await editing.press("Control+Enter")
  await page.locator("article message-content").filter({hasText:"Edited while held"}).waitFor()
  await post(page, "Deleted while held")
  const removed = await page.locator("article").filter({hasText:"Deleted while held"}).getAttribute("data-message-id")
  await deleteFrom(page, page.request, "/rooms/1/messages/"+removed)
  await post(page, "Held until the gap closes")
  await arrival
  await other.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
  assert.equal(await other.getByText("Held until the gap closes").count(), 0)
  assert.equal(await other.getByText(/while held/).count(), 0)
  await other.getByText("Later messages").scrollIntoViewIfNeeded()
  await other.getByText("Held until the gap closes",{exact:true}).waitFor()
  const caughtUp = [...actual, "Edited while held", "Held until the gap closes"]
  assert.deepEqual(await other.locator("article [dir=auto]").allTextContents(), caughtUp)
  await other.reload()
  await other.waitForSelector("[data-connected]",{state:"attached"})
  // Jumping must leave the draft in the same editor even if the tab
  // cannot save it to local storage before a navigation.
  const composer = other.locator("#composer [contenteditable=true]")
  await other.evaluate(() => { Storage.prototype.setItem = () => { throw new Error("quota") } })
  await composer.pressSequentially("Draft before jump")
  const original = await composer.elementHandle()
  await other.getByText("Jump to latest").click()
  await other.waitForURL("**/rooms/1")
  await other.waitForSelector("[data-connected]",{state:"attached"})
  await other.getByText("Held until the gap closes",{exact:true}).waitFor()
  assert.equal(await composer.textContent(), "Draft before jump")
  assert.ok(await original.evaluate(node => node.isConnected))
  await composer.press("ControlOrMeta+a")
  await composer.press("Backspace")
  await other.getByText("Earlier messages").scrollIntoViewIfNeeded()
  await other.getByText("Anchor",{exact:true}).waitFor()
  assert.deepEqual(await other.locator("article [dir=auto]").allTextContents(), caughtUp)
  await other.locator("article").last().getByRole("button",{name:"Message options"}).click()
  assert.equal(await other.getByRole("link", {name:"Edit message"}).count(), 0)
  await other.keyboard.press("Escape")
  // Return to the permalink and send across the gap as in Once. The
  // confirmed send must follow the current tail without resurrecting deletes.
  await other.locator("article").first().locator(".permalink").click()
  await other.locator("article.search-highlight").getByText("Anchor").waitFor()
  await other.waitForSelector("[data-connected]",{state:"attached"})
  assert.equal(await other.getByText("Edited while held").count(), 0)
  await composer.pressSequentially("Mine")
  await composer.press("Enter")
  await other.locator("article message-content").getByText("Mine",{exact:true}).waitFor()
  assert.deepEqual((await other.locator("article [dir=auto]").allTextContents()).slice(-3), [...caughtUp.slice(-2),"Mine"])
  assert.equal(await other.getByText("Deleted while held").count(), 0)

  // Reach the live tail by paging from a permalink, without a send
  // resetting the window. Reconnect with an editor open at that tail.
  await other.reload()
  await other.locator("article.search-highlight").getByText("Anchor").waitFor()
  await other.waitForSelector("[data-connected]",{state:"attached"})
  await other.getByText("Later messages").scrollIntoViewIfNeeded()
  await other.locator("article message-content").getByText("Mine",{exact:true}).waitFor()

  // Use the actual consumer to interrupt the reader without navigating.
  await post(other, "Before draft")
  const own = other.locator("article").filter({hasText:"Before draft"})
  await messageAction(own, "Edit message")
  const draft = other.locator("article lexxy-editor [contenteditable=true]")
  await draft.filter({hasText:"Before draft"}).waitFor()
  await replace(draft, "Local draft")
  await draft.press("Escape")
  await own.getByText("Before draft",{exact:true}).waitFor()
  await post(page, "Someone else's newer post")
  await other.getByText("Someone else's newer post",{exact:true}).waitFor()
  await composer.pressSequentially("Unsent")
  await composer.press("ArrowUp")
  assert.equal(await composer.textContent(), "Unsent")
  await composer.press("ControlOrMeta+a")
  await composer.press("Backspace")
  await other.waitForFunction(() => document.getElementById("composer").isBlank)
  await composer.press("ArrowUp")
  await draft.filter({hasText:"Before draft"}).waitFor()
  assert.equal(await draft.textContent(), "Before draft")
  await replace(draft, "   ")
  await draft.press("Control+Enter")
  await other.getByRole("alert").filter({hasText:"Enter a message."}).waitFor()
  assert.deepEqual(await draft.evaluate(el=>el.ariaDescribedByElements?.map(node=>node.innerText)),["Enter a message."])
  assert.equal(await draft.textContent(), "   ")
  await replace(draft, "Local draft")
  await draft.evaluate(field => {
    const text = document.createTreeWalker(field,NodeFilter.SHOW_TEXT).nextNode()
    getSelection().setBaseAndExtent(text,2,text,6)
  })
  const position = (await draft.boundingBox()).y
  const interrupt = async whileAway => {
    await cableConnection(other, "disconnect")
    await whileAway()
    await cableConnection(other, "connect")
  }
  // Post through the real controller without echoing the backlog to
  // the sender. It will reopen the permalink after the interruption.
  await cableConnection(page, "disconnect")
  await interrupt(async () => {
    for (let i=0;i<85;i++) await post(page, "Catch up " + i)
  })
  await other.getByText("Catch up 84",{exact:true}).waitFor()
  const recovered = other.locator("article [dir=auto]").filter({hasText:/^Catch up /})
  assert.deepEqual(await recovered.allTextContents(), Array.from({length:85},(_,i)=>"Catch up "+i))
  assert.equal(await draft.textContent(), "Local draft")
  assert.deepEqual(await draft.evaluate(field => [field === document.activeElement, getSelection().anchorOffset, getSelection().focusOffset]), [true,2,6])
  assert.ok(Math.abs((await draft.boundingBox()).y - position) < 2)
  // The draft is now outside the newest 300 posts. A fresh window
  // around it should retain the editor without pretending to be current.
  const anchor = await draft.evaluate(field => field.closest("article").dataset.messageId)
  await post(other, "Second editable post")
  await other.getByText("Second editable post",{exact:true}).waitFor()
  await composer.press("ArrowUp")
  await draft.nth(1).filter({hasText:"Second editable post"}).waitFor()
  await replace(draft.nth(1), "Second draft")
  await interrupt(async () => {
    for (let i=0;i<220;i++) await post(page, "Overflow " + i)
  })
  assert.deepEqual(await draft.evaluateAll(fields => fields.map(field => field.textContent)), ["Local draft", "Second draft"])
  await draft.nth(1).press("Escape")
  await other.getByText("Second editable post",{exact:true}).waitFor()
  await page.goto(new URL("/rooms/1/@" + anchor, page.url()).href)
  await page.waitForSelector("[data-connected]", {state:"attached"})
  assert.equal(await draft.textContent(), "Local draft")
  assert.ok(await other.getByText("Jump to latest").isVisible())
  assert.equal(await other.getByText("Overflow 219").count(), 0)
  await draft.press("Control+Enter")
  for (const tab of [page,other]) await tab.locator("article [dir=auto]").filter({hasText:"Local draft"}).waitFor()
  const moderated = page.locator("article").filter({hasText:"Local draft"})
  await messageAction(moderated, "Edit message")
  page.once("dialog", dialog => dialog.accept())
  await page.getByRole("button", {name:"Delete message"}).click()
  await other.getByText("Local draft",{exact:true}).waitFor({state:"detached"})
  await page.locator("article .message__body-content--editing").waitFor({state:"detached"})
  const reading = other.getByText("Catch up 15", {exact:true})
  await reading.evaluate(node => node.scrollIntoView({block:"center"}))
  const beforeReconnect = (await reading.boundingBox()).y
  await interrupt(async () => {
    const deleted = page.locator("article").filter({hasText:"Catch up 16"})
    await messageAction(deleted, "Edit message")
    page.once("dialog", dialog => dialog.accept())
    await page.getByRole("button", {name:"Delete message"}).click()
    await page.locator("article .message__body-content--editing").waitFor({state:"detached"})
  })
  assert.ok(Math.abs((await reading.boundingBox()).y - beforeReconnect) < 2)
  assert.equal(await other.getByText("Catch up 16", {exact:true}).count(), 0)

  // The first visible post can itself disappear during a disconnect.
  // Keep the surviving conversation in place instead of jumping to now.
  const firstVisible = await other.locator("[data-stream] article").evaluateAll(posts =>
    posts.find(post => post.getBoundingClientRect().bottom > 0).dataset.messageId)
  const top = (await reading.boundingBox()).y
  await interrupt(() => deleteFrom(page, page.request, "/rooms/1/messages/"+firstVisible))
  assert.equal(await other.locator("#message_"+firstVisible).count(),0)
  assert.ok(await reading.isVisible(), "lost the reader's place after deleting the first visible post")
  assert.ok(Math.abs((await reading.boundingBox()).y - top) < 2)
  assert.equal(await other.getByText("Overflow 219").count(),0)

  // Both viewport edges may disappear in the same moderation pass.
  const edges = await other.locator("[data-stream] article").evaluateAll(posts => {
    const visible = posts.filter(post => post.getBoundingClientRect().bottom > 0 && post.getBoundingClientRect().top < innerHeight)
    return [visible[0],visible.at(-1)].map(post => post.dataset.messageId)
  })
  const beforeRemoval = (await reading.boundingBox()).y
  await interrupt(async () => {
    for (const id of edges) await deleteFrom(page, page.request, "/rooms/1/messages/"+id)
  })
  for (const id of edges) assert.equal(await other.locator("#message_"+id).count(),0)
  assert.ok(await reading.isVisible(), "lost the conversation after deleting both edges")
  assert.ok(Math.abs((await reading.boundingBox()).y - beforeRemoval) < 2)

  // Opening the deleted permalink afresh has no reading position to restore.
  await page.goto(url+"/rooms/1/@"+firstVisible)
  await page.waitForSelector("[data-connected]", {state:"attached"})
  await page.getByText("Overflow 219",{exact:true}).waitFor()
  assert.equal(await page.locator("article.search-highlight").count(),0)

  // One full page in an empty room must replace even a stale article
  // from another room. Never trust the client's list of visible IDs.
  const stale = await other.locator("article").first().evaluate(article => article.outerHTML)
  for (const tab of [page,other]) {
    await tab.goto(url+"/rooms/2")
    await tab.waitForSelector("[data-connected]",{state:"attached"})
    assert.equal(await tab.locator("article").count(),0)
  }
  await cableConnection(page, "disconnect")
  const exact = Array.from({length:40},(_,i)=>"Full page "+i)
  await interrupt(async () => {
    await other.locator("#messages_room_2").evaluate((room,html) => room.insertAdjacentHTML("beforeend",html), stale)
    for (const body of exact) await post(page,body)
  })
  assert.deepEqual(await other.locator("article [dir=auto]").allTextContents(),exact)

  // A moderator removes the boundary post between two history reads.
  // Catch up in place so the reader can finish an unsent reply.
  const boundary = await other.locator("article").nth(1).getAttribute("data-message-id")
  await composer.pressSequentially("Still writing")
  await composer.evaluate(editor => editor.dataset.original = "true")
  await other.evaluate(() => window.scrollTo(0,document.body.scrollHeight))
  let removedBoundary = false
  await other.route("**/rooms/2/messages?before="+boundary, async route => {
    await deleteFrom(page, page.request, "/rooms/2/messages/"+boundary)
    removedBoundary = true
    await route.continue()
  }, {times:1})
  await interrupt(() => post(page,"Newest"))
  assert.ok(removedBoundary)
  assert.equal(await composer.getAttribute("data-original"),"true")
  assert.equal(await composer.textContent(),"Still writing")
  assert.deepEqual(await other.locator("article [dir=auto]").allTextContents(),[exact[0],...exact.slice(2),"Newest"])
} finally {
  await browser.close()
}
