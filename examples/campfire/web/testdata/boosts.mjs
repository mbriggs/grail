import {openEditor} from "./editor.mjs"
import {cableConnection} from "./connection.mjs"
import {delayedFrame, deleteFrom, messageAction} from "./actions.mjs"
import assert from "node:assert/strict"
import {launch, launchMedia, mediaEngine, request, touchContext} from "../../testdata/browser.mjs"

const [url, ada, pat] = process.argv.slice(2)
const browser = await launch()
let phone = browser
try {
  const {context,tab,field,room,empty} = await openEditor(browser,url,ada)
  const edit = tab.locator("article lexxy-editor [contenteditable=true]")
  await room(1)
  await field.pressSequentially("Time to :camp")
  const choices = tab.locator(".lexxy-prompt-menu__item")
  await choices.nth(1).waitFor()
  assert.deepEqual((await choices.allInnerTexts()).map(s => s.trim()), [":campfire:", ":basecamp:"])
  await field.press("Tab")
  const image = 'img.custom-emoji[alt=":campfire:"]'
  await field.locator(image).click()
  await field.press("Enter")
  const post = tab.locator("article").filter({hasText:"Time to"})
  await post.locator(image).waitFor()
  await empty()
  await room(1)
  await messageAction(post, "Edit message")
  await edit.locator(image).waitFor()
  await edit.press("End")
  await edit.pressSequentially("!")
  await edit.press("Control+Enter")
  await edit.waitFor({state:"detached"})
  await post.locator(image).waitFor()

  await field.pressSequentially(":base")
  await choices.filter({hasText:":basecamp:"}).click()
  await field.locator('img[alt=":basecamp:"]').waitFor()
  await field.press("Enter")
  const large = tab.locator('article [data-emoji-only=true] img[alt=":basecamp:"]')
  await large.waitFor()
  const height = locator => locator.evaluate(img => img.getBoundingClientRect().height)
  assert.ok(await height(large) > 2 * await height(post.locator(image)))
  await empty()

  if (mediaEngine !== "chromium") phone = await launchMedia()
  const spectator = await touchContext(phone)
  await spectator.addCookies([{url,name:"session_token",value:pat}])
  const reader = await spectator.newPage()
  reader.setDefaultTimeout(5000)
  await reader.goto(url+"/rooms/1")
  await reader.waitForSelector("[data-connected]", {state:"attached"})
  assert.match(await reader.locator("meta[name=viewport]").getAttribute("content"), /interactive-widget=resizes-content/)
  // Simulate the layout space left above a phone keyboard.
  async function resizePhone(height) {
    await reader.setViewportSize({width:390,height})
    await reader.waitForFunction(h => innerHeight === h, height)
    await reader.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
  }
  async function checkBoostPosition(input) {
    const box = await input.boundingBox()
    const composer = await reader.locator("#composer").boundingBox()
    assert.ok(box.y >= 0 && box.y + box.height <= composer.y, JSON.stringify({box,composer}))
    assert.ok(await input.evaluate(node => document.activeElement === node))
  }
  const observed = reader.locator("article").filter({hasText:"Time to"})
  await observed.evaluate(article => article.scrollIntoView({block:"end"}))
  // Neither the presentation update nor the sibling boosts stream should
  // replace the reader’s open Turbo frame or reset its selection.
  await observed.getByRole("button",{name:"Message options"}).tap()
  const boostDraft = observed.getByRole("combobox",{name:"Add a boost"})
  async function typeWhileLoading(link, typeDraft, focus = boostDraft) {
    const loading = Promise.withResolvers()
    await reader.route("**/boosts/new", async route => {
      await loading.promise
      await route.continue()
    }, {times:1})
    const boostRequest = reader.waitForRequest("**/boosts/new")
    await link.tap()
    await boostRequest
    let frame, finish, attempt
    try {
      const draft = observed.locator(".boost-draft")
      frame = await draft.evaluateHandle(input => input.parentElement)
      assert.ok(await draft.evaluate(input => input === document.activeElement && input.matches(":enabled")))
      finish = await typeDraft(draft)
      // Finish an IME edit when Turbo has the response. If Turbo proceeds
      // immediately, wait for the replacement to expose any duplicated text.
      if (finish) attempt = await frame.evaluateHandle(node => ({
        ready: new Promise(resolve => {
          node.addEventListener("turbo:before-frame-render", event => {
            queueMicrotask(() => resolve(event.defaultPrevented || node.loaded))
          }, {once:true})
        })
      }))
    } finally {
      loading.resolve()
    }
    if (finish) {
      await attempt.evaluate(state => state.ready)
      await attempt.dispose()
      await finish()
    }
    await frame.evaluate(node => node.loaded)
    await frame.dispose()
    assert.ok(await focus.evaluate(node => node === document.activeElement), "late boost changed the typing target")
    assert.equal(await observed.locator(".boost-draft").count(),0)
  }
  await typeWhileLoading(observed.getByRole("link",{name:"New boost"}), async draft => {
    await resizePhone(430)
    await checkBoostPosition(draft)
    await reader.keyboard.type("Hey")
    // The response is ready, but Turbo has not yet replaced the field.
    await draft.evaluate(input => {
      window.addEventListener("turbo:before-frame-render", () => {
        input.setRangeText("!",3,3)
        input.setSelectionRange(1,3)
      }, {once:true})
    })
  })
  assert.equal(await boostDraft.inputValue(),"Hey!")
  await checkBoostPosition(boostDraft)
  await resizePhone(844)
  async function checkDraft() {
    assert.deepEqual(await boostDraft.evaluate(input => [input.value,input.selectionStart,input.selectionEnd]),["Hey!",1,3])
  }
  await checkDraft()
  await messageAction(post, "Edit message")
  await edit.locator(image).waitFor()
  await edit.press("End")
  await edit.pressSequentially(" Updated")
  await edit.press("Control+Enter")
  await observed.locator(".lexxy-content").filter({hasText:"Updated"}).waitFor()
  await checkDraft()
  const addBoost = post.getByRole("link", {name:"New boost"})
  // A Turbo frame is interactive as soon as it enters the DOM. Type in
  // that first microtask, before the deferred frame-load notification.
  await tab.evaluate(() => {
    const observer = new MutationObserver(() => {
      const input = document.querySelector(".boost-form input[role=combobox]")
      if (!input) return
      observer.disconnect()
      input.focus()
      input.setRangeText("Yes :camp",0,0,"end")
      input.dispatchEvent(new InputEvent("input",{bubbles:true,inputType:"insertText",data:"Yes :camp"}))
    })
    observer.observe(document.body,{childList:true,subtree:true})
  })
  await post.getByRole("button",{name:"Message options"}).click()
  await addBoost.click()
  const boost = post.getByRole("combobox", {name:"Add a boost"})
  const option = post.locator('[role=option][aria-selected=true]')
  await option.waitFor()
  assert.equal(await option.getAttribute("id"), await boost.getAttribute("aria-activedescendant"))
  await boost.press("Enter")
  assert.equal(await boost.inputValue(),"Yes :campfire:")
  assert.equal(await boost.getAttribute("aria-expanded"),"false")
  await boost.fill(":ca")
  await option.click()
  assert.equal(await boost.inputValue(),":campfire:")
  await boost.pressSequentially(" :")
  await option.waitFor()
  await boost.press("Escape")
  assert.equal(await boost.inputValue(),":campfire: :")
  assert.equal(await boost.getAttribute("aria-activedescendant"),null)
  // maxlength would silently truncate 16 Unicode code points to eight here.
  const fires = "🔥".repeat(16)
  await boost.clear()
  await tab.keyboard.insertText(fires)
  assert.equal(await boost.inputValue(), fires)
  assert.ok(await boost.evaluate(input => input.checkValidity()))
  await tab.keyboard.insertText("!")
  assert.equal(await boost.evaluate(input => input.checkValidity()),false)
  // Scripted emoji completions must obey the same limit.
  for (const [prefix,valid] of [["Great :ca",true],["Longer :ca",false]]) {
    await boost.fill(prefix)
    await option.waitFor()
    await boost.press("Enter")
    assert.equal(await boost.inputValue(),prefix.replace(":ca",":campfire:"))
    assert.equal(await boost.evaluate(input => input.checkValidity()),valid)
  }
  await boost.fill("   ")
  assert.equal(await boost.evaluate(input => input.checkValidity()),false)
  await boost.fill(":campfire:")
  const token = await tab.locator('meta[name="csrf-token"]').getAttribute("content")
  assert.ok(token)
  const action = await boost.evaluate(input => input.form.action)
  const [submission] = await Promise.all([
    tab.waitForRequest(r => r.url() === action && r.method() === "POST"),
    post.getByRole("button",{name:"Submit"}).click()
  ])
  assert.equal(await submission.headerValue("x-csrf-token"),token)
  const payload = new URLSearchParams(submission.postData())
  assert.equal(payload.get("boost[content]"),":campfire:")
  // The token belongs to this visitor's form. A row sent to others must not carry one.
  assert.ok(payload.get("authenticity_token"))
  await post.locator(".boost " + image).waitFor()
  await observed.locator(".boost " + image).waitFor()
  assert.equal(await observed.locator('.boost [name="authenticity_token"], .boost meta').count(),0)
  assert.equal(await observed.getByRole("button",{name:"Delete this boost"}).count(),0)
  await checkDraft()
  const portrait = observed.getByRole("link",{name:"Ada boosted :campfire:"})
  await portrait.locator("img").evaluate(img => img.decode())
  assert.equal(await portrait.getAttribute("href"),"/users/1")
  assert.equal(await portrait.getAttribute("data-turbo-frame"),"_top")
  assert.ok(await observed.locator(".boost-content").isDisabled())
  await boost.waitFor({state:"detached"})
  await post.getByRole("button",{name:"Message options"}).click()
  await addBoost.waitFor()
  await tab.keyboard.press("Escape")
  await room(1)
  await post.locator(".boost " + image).waitFor()
  const content = post.locator(".boost-content")
  const removeBoost = post.getByRole("button",{name:"Delete this boost"})
  assert.equal(await removeBoost.count(),0)
  assert.equal(await content.getAttribute("aria-describedby"),"boost-delete-help")
  await content.click()
  assert.equal(await content.getAttribute("aria-expanded"),"true")
  await content.click()
  assert.equal(await removeBoost.count(),0)
  await content.press("Enter")
  assert.ok(await removeBoost.evaluate(button => document.activeElement === button))
  await removeBoost.click()
  await post.locator(".boost").waitFor({state:"detached"})
  await observed.locator(".boost").waitFor({state:"detached"})
  // Disconnect with a focused draft. Reconnect must restore missed boosts
  // without replacing the form or its selection.
  await cableConnection(reader, "disconnect")
  await messageAction(post, "Edit message")
  await edit.locator(image).waitFor()
  await edit.press("End")
  await edit.pressSequentially(" Offline")
  await edit.press("Control+Enter")
  await edit.waitFor({state:"detached"})
  await post.locator(".lexxy-content").filter({hasText:"Offline"}).waitFor()
  const options = post.getByRole("button",{name:"Message options"})
  const actions = post.locator(".message__actions-menu")
  assert.equal(await actions.count(),0)
  await options.click()
  await actions.waitFor()
  await tab.keyboard.press("Escape")
  await actions.waitFor({state:"hidden"})
  await options.click()
  assert.equal(await actions.count(),1)
  const copy = actions.getByRole("button",{name:"Copy link"})
  // A clipboard response belongs to the opening that requested it.
  for (const denied of [false,true]) {
    const outcome = await copy.evaluate(async (button,denied) => {
      const menu = button.closest("message-actions")
      const pending = Promise.withResolvers()
      const prompt = window.prompt
      let prompted = false
      navigator.clipboard.writeText = () => pending.promise
      window.prompt = () => { prompted = true }
      try {
        button.click()
        menu.hidePopover()
        menu.showPopover()
        if (denied) pending.reject(new Error("denied"))
        else pending.resolve()
        await pending.promise.catch(() => {})
        return [button.textContent,prompted]
      } finally {
        delete navigator.clipboard.writeText
        window.prompt = prompt
      }
    },denied)
    assert.deepEqual(outcome,["Copy link",false])
  }
  const permalink = new URL(await post.locator(".permalink").getAttribute("href"),url).href
  await tab.evaluate(() => { navigator.clipboard.writeText = async () => { throw new Error("denied") } })
  const prompt = tab.waitForEvent("dialog")
  const denied = copy.click()
  const dialog = await prompt
  const fallback = dialog.defaultValue()
  await dialog.dismiss()
  await denied
  assert.equal(fallback,permalink)
  await tab.evaluate(() => { delete navigator.clipboard.writeText })
  await copy.click()
  await actions.getByText("Copied").waitFor()
  assert.equal(await tab.evaluate(() => navigator.clipboard.readText()),permalink)
  await field.click()
  await actions.waitFor({state:"hidden"})
  await options.click()
  await copy.waitFor()
  assert.equal(await actions.getByRole("button",{name:"Thumbs up"}).count(),1)
  const reactions = post.locator(".quick-boosts button")
  await reactions.nth(7).waitFor()
  const displayed = await reactions.allTextContents()
  assert.deepEqual(displayed,["👍","👏","👋","💪","❤️","😂","🎉","🔥"])
  const labels = ["Thumbs up","Clapping","Waving hand","Muscle","Red heart","Face with tears of joy","Party popper","Fire"]
  const submitted = await reactions.evaluateAll(buttons => buttons.map(button => [
    button.title, button.getAttribute("aria-label"), new FormData(button.form, button).get("boost[content]")
  ]))
  assert.deepEqual(submitted,labels.map((label,i) => [label,label,displayed[i]]))
  await reactions.last().click()
  await post.locator(".boost").getByText("🔥").waitFor()
  await cableConnection(reader, "connect")
  await observed.locator(".boost").getByText("🔥").waitFor()
  await observed.locator(".lexxy-content").filter({hasText:"Offline"}).waitFor()
  await checkDraft()
  const detail = await context.newPage()
  await detail.goto(new URL(await post.getByText("View message").getAttribute("href"), url).href)
  assert.equal(await detail.getByRole("button",{name:"Message options"}).count(),0)
  // Cancel reads the list before the other tab deletes the boost, but
  // its response reaches this tab after the live removal.
  await post.getByRole("link",{name:"Add a boost"}).click()
  await boost.waitFor()
  const editorFrame = post.locator("turbo-frame:has(> .boost-form)")
  await delayedFrame(editorFrame, "**/boosts", post.getByRole("link",{name:"Cancel"}), async () => {
    await detail.locator(".boost-content").click()
    await detail.getByRole("button",{name:"Delete this boost"}).click()
    await detail.locator(".boost").waitFor({state:"detached"})
    await observed.locator(".boost").waitFor({state:"detached"})
    await post.locator(".boost").waitFor({state:"detached"})
  })
  await boost.waitFor({state:"detached"})
  assert.equal(await post.locator(".boost").count(),0)
  await detail.close()
  await checkDraft()
  await observed.getByRole("button",{name:"Submit"}).tap()
  await post.locator(".boost").getByText("Hey!").waitFor()
  const inlineBoost = observed.getByRole("link",{name:"Add a boost"})
  // Turbo loads a link early once the pointer rests on it. The next tap would then use that
  // response, and the request that the steps below hold back would never be sent.
  await reader.evaluate(() => document.head.insertAdjacentHTML("beforeend",'<meta name="turbo-prefetch" content="false">'))
  await reader.route("**/boosts/new", route => route.abort(), {times:1})
  const failedBoost = reader.waitForEvent("requestfailed", req => req.url().endsWith("/boosts/new"))
  await inlineBoost.tap()
  await failedBoost
  await observed.locator(".boost-draft").waitFor({state:"detached"})
  await observed.evaluate(article => article.scrollIntoView({block:"end"}))
  await typeWhileLoading(inlineBoost, () => reader.keyboard.type(":camp"))
  await resizePhone(430)
  await checkBoostPosition(boostDraft)
  await observed.locator('[role=option][aria-selected=true]').waitFor()
  await boostDraft.press("Enter")
  assert.equal(await boostDraft.inputValue(),":campfire:")
  await observed.getByRole("link",{name:"Cancel"}).tap()
  await boostDraft.waitFor({state:"detached"})
  await resizePhone(844)
  // The keyboard owns the unfinished text until the reader picks a character.
  if (mediaEngine === "chromium") {
    const ime = await spectator.newCDPSession(reader)
    await typeWhileLoading(inlineBoost, async draft => {
      await ime.send("Input.imeSetComposition", {text:"に", selectionStart:1, selectionEnd:1})
      assert.equal(await draft.inputValue(),"に")
      return () => ime.send("Input.insertText", {text:"日"})
    })
    assert.equal(await boostDraft.inputValue(),"日")
    await ime.detach()
    await observed.getByRole("link",{name:"Cancel"}).tap()
    await boostDraft.waitFor({state:"detached"})
  }
  // A slow response must not redirect the next keystroke into the wrong draft.
  const phoneEditor = reader.locator("#composer [contenteditable=true]")
  await typeWhileLoading(inlineBoost, async draft => {
    await draft.fill("OK")
    await draft.evaluate(input => input.dispatchEvent(new CompositionEvent("compositionstart")))
    return async () => {
      assert.ok(await draft.evaluate(input => input === document.activeElement))
      await phoneEditor.tap()
    }
  }, phoneEditor)
  assert.equal(await boostDraft.inputValue(),"OK")
  await observed.getByRole("link",{name:"Cancel"}).tap()
  await boostDraft.waitFor({state:"detached"})
  await typeWhileLoading(inlineBoost, async draft => {
    await reader.keyboard.insertText(fires)
    assert.equal(await draft.inputValue(), fires)
    await phoneEditor.tap()
    await reader.keyboard.type("New")
  }, phoneEditor)
  await reader.keyboard.type(" message")
  assert.equal(await phoneEditor.innerText(),"New message")
  assert.equal(await boostDraft.inputValue(),fires)
  await observed.getByRole("link",{name:"Cancel"}).tap()
  await boostDraft.waitFor({state:"detached"})
  await observed.locator(".boost-content").tap()
  const deleteOnPhone = observed.getByRole("button",{name:"Delete this boost"})
  assert.ok(await deleteOnPhone.evaluate(button => document.activeElement === button))
  await deleteOnPhone.tap()
  await post.locator(".boost").waitFor({state:"detached"})
  await phoneEditor.tap()
  await resizePhone(430)
  const box = await phoneEditor.boundingBox()
  assert.ok(box.y > 0 && box.y + box.height <= 430, JSON.stringify(box))
  assert.ok(await phoneEditor.evaluate(node => node === document.activeElement))
  await spectator.close()

  // A quote carries visible text. Only the original keeps the signed slot.
  const originalEmoji = "#" + await post.getAttribute("id")
  const emojiPath = await post.locator(image).getAttribute("src")
  await messageAction(post, "Reply")
  await field.locator("blockquote").filter({hasText:":campfire:"}).waitFor()
  assert.equal(await field.locator("blockquote img").count(),0)
  await field.pressSequentially("Quoted icon")
  await field.press("Enter")
  const quoted = tab.locator("article").filter({hasText:"Quoted icon"})
  await quoted.locator("blockquote " + image).waitFor()
  await empty()

  // Leave the open tab's cookies intact, including the stale session token.
  const elsewhere = await request.newContext({storageState:await context.storageState()})
  const remove = path => deleteFrom(tab, elsewhere, path)
  await room(1)
  const cached = await elsewhere.get(url + emojiPath)
  assert.equal(cached.status(),200)
  const etag = cached.headers().etag
  assert.ok(etag)
  const validate = () => elsewhere.get(url + emojiPath,{headers:{"If-None-Match":etag}})
  assert.equal((await validate()).status(),304)
  await cableConnection(tab, "disconnect")
  await remove(emojiPath)
  assert.equal((await validate()).status(),404)
  await cableConnection(tab, "connect")
  await tab.locator(originalEmoji).filter({hasText:"☒"}).waitFor()
  await quoted.locator("blockquote").filter({hasText:":campfire:"}).waitFor()
  assert.equal(await tab.locator(image).count(),0)
  await elsewhere.dispose()
} finally {
  if (phone !== browser) await phone.close()
  await browser.close()
}
