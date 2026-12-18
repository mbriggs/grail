import {openEditor} from "./editor.mjs"
import {messageAction} from "./actions.mjs"
import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, ada, pat] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const {context,login,tab,field,room,restored,empty} = await openEditor(browser,url,ada)
  // Try to focus the editable node in the microtask before Lexxy's
  // first animation frame. Early keystrokes would be lost.
  await tab.addInitScript(() => {
    const mount = new MutationObserver(() => {
      const input = document.querySelector("lexxy-editor [contenteditable=true]")
      if (!input) return
      mount.disconnect()
      input.focus()
      window.earlyFocus = document.activeElement === input
    })
    mount.observe(document,{childList:true,subtree:true})
  })
  await room(1)
  assert.equal(await tab.evaluate(()=>window.earlyFocus),false)
  await field.pressSequentially("Still writing this")
  for (const width of [390,1280]) {
    await tab.setViewportSize({width,height:844})
    await tab.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
    const box = await field.boundingBox()
    assert.ok(box.y > 720 && box.y + box.height <= 844, JSON.stringify(box))
    assert.ok(box.x >= 0 && box.x + box.width <= width + 1)
    if (process.env.ONCE_CAPTURE) await tab.screenshot({path:process.env.ONCE_CAPTURE + "compose-" + width + ".png"})
  }
  await room(2)
  await empty()
  await field.pressSequentially("And this one too")
  await room(1)
  await restored("Still writing this")
  assert.ok(await field.evaluate(node => document.activeElement === node), "restored draft should be ready for typing")
  await tab.keyboard.type(" after switching")
  await restored("Still writing this after switching")
  await field.press("Enter")
  await tab.locator("article").getByText("Still writing this").waitFor()
  await empty()
  await room(2)
  await restored("And this one too")
  assert.ok(await field.evaluate(node => document.activeElement === node))
  const phone = await browser.newPage({hasTouch:true,viewport:{width:390,height:844},storageState:await context.storageState()})
  await phone.goto(url+"/rooms/2")
  const mobileDraft = phone.locator("#composer [contenteditable=true]")
  await mobileDraft.filter({hasText:"And this one too"}).waitFor()
  assert.ok(await mobileDraft.evaluate(node => document.activeElement !== node))
  const search = phone.locator(".search-link")
  assert.ok(await search.isVisible())
  const width = (await mobileDraft.boundingBox()).width
  await mobileDraft.tap()
  assert.ok(await search.isHidden())
  assert.ok((await mobileDraft.boundingBox()).width > width)
  assert.ok(await phone.getByRole("button",{name:"Formatting",exact:true}).isHidden())
  for (const button of ["Attach files","Send"]) {
    const box = await phone.getByRole("button",{name:button,exact:true}).boundingBox()
    assert.ok(box && box.x + box.width <= 390, button)
  }
  await mobileDraft.evaluate(node => node.blur())
  assert.ok(await search.isVisible())
  await phone.close()
  await room(1)
  await empty()
  // The room shortcut works from the page, but leaves selection keys alone.
  await tab.evaluate(() => {
    window.editClicks = 0
    document.addEventListener("click", event => {
      if (event.target.matches(".edit-message")) window.editClicks++
    })
  })
  await field.press("Shift+ArrowUp")
  assert.equal(await tab.evaluate(() => window.editClicks),0)
  await field.evaluate(node => node.blur())
  const shortcutEdit = tab.locator("article lexxy-editor [contenteditable=true]")
  assert.ok(await tab.evaluate(() => document.activeElement === document.body))
  await tab.keyboard.press("ArrowUp")
  await shortcutEdit.filter({hasText:"Still writing this after switching"}).waitFor()
  await shortcutEdit.press("Escape")
  await shortcutEdit.waitFor({state:"detached"})
  await room(1)
  await empty()
  // Bypass the sidebar and header, regardless of how many rooms are listed.
  await tab.keyboard.press("Tab")
  const skip = tab.getByRole("link",{name:"Skip to main content"})
  assert.ok(await skip.evaluate(link => link === document.activeElement && link.getBoundingClientRect().left >= 0))
  await tab.keyboard.press("Enter")
  await tab.keyboard.press("Tab")
  assert.ok(await tab.evaluate(() => !!document.activeElement.closest("article.message")))
  await login(pat)
  await room(2)
  await empty()
  await login(ada)
  await room(2)
  await restored("And this one too")
  await room(1)
  await tab.getByRole("button",{name:"Formatting",exact:true}).click()
  const tool = tab.locator("#composer lexxy-toolbar button:visible").first()
  assert.ok((await tool.boundingBox()).y > (await field.boundingBox()).y)
  await field.pressSequentially("line one")
  await field.press("Enter")
  await field.pressSequentially("line two")
  assert.equal(await tab.locator("article").count(),1)
  await field.press("Control+Enter")
  await tab.locator("article").getByText("line two").waitFor()
  await empty()
  await field.pressSequentially("Hello ~~Claude~~ World")
  await field.press("Enter")
  await tab.locator("article s").getByText("Claude").waitFor()
  await empty()

  const formatted = tab.locator("article").filter({hasText:"Claude"})
  await messageAction(formatted, "Edit message")
  const edit = tab.locator("article lexxy-editor [contenteditable=true]")
  await edit.filter({hasText:"Claude"}).waitFor()
  const strike = edit.locator(".lexxy-content__strikethrough")
  assert.equal(await strike.textContent(),"Claude")
  assert.match(await strike.evaluate(el => getComputedStyle(el).textDecorationLine),/line-through/)
  for (const [width,height] of [[375,720],[1280,844]]) {
    await tab.setViewportSize({width,height})
    await tab.emulateMedia({colorScheme:width === 375 ? "dark" : "light"})
    await tab.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
    if (process.env.ONCE_CAPTURE) await tab.screenshot({animations:"disabled",path:process.env.ONCE_CAPTURE+"edit-"+width+".png"})
    assert.equal(await edit.getAttribute("aria-label"),"Edit message")
    assert.ok(await edit.evaluate(el => el === document.activeElement))
    const toolbar = formatted.locator("lexxy-toolbar")
    assert.equal(await toolbar.isVisible(),width >= 640)
    assert.equal(await toolbar.locator("button[name=underline]:visible, lexxy-highlight-dropdown:visible").count(),0)
    for (const input of [edit, field]) {
      assert.ok(await input.evaluate(el => {
        const background = getComputedStyle(el.closest("lexxy-editor")).backgroundColor
        return background === getComputedStyle(document.body).backgroundColor && background !== getComputedStyle(el).color
      }), "Editor must follow the room theme")
    }
    const text = await edit.boundingBox()
    assert.ok(text.width >= 210 && text.y > 55, JSON.stringify(text))
    for (const control of [formatted.getByRole("button",{name:"Save changes"}),
      formatted.getByRole("button",{name:"Delete message"}),formatted.getByRole("link",{name:"Close editor and discard changes"})]) {
      const box = await control.boundingBox()
      assert.ok(box.x >= 0 && box.x+box.width <= width && box.y >= text.y+text.height && box.y+box.height < height-55, JSON.stringify(box))
    }
  }
  await edit.press("End")
  await edit.pressSequentially("!")
  await edit.press("Control+Enter")
  await edit.waitFor({state:"detached"})
  await formatted.locator("[dir=auto]").filter({hasText:"World!"}).waitFor()
  assert.equal(await formatted.locator("s").textContent(),"Claude")

  const original = await formatted.locator(".permalink").evaluate(link => link.href)
  // A direct visit has no room timeline or composer to initialize the editor.
  const direct = await context.newPage()
  const single = await formatted.getByText("View message",{exact:true}).evaluate(link=>link.href)
  await direct.route("**/assets/lexxy.min.js",route=>route.abort(),{times:1})
  await direct.goto(single+"/edit")
  const fallback = direct.getByLabel("Edit message")
  const saved = await fallback.inputValue()
  assert.match(saved,/<s>Claude<\/s>/)
  // When Lexxy fails to load, a rejected edit must stay editable as source
  // even if the module loads successfully on the error page.
  const rejected = "\n</textarea><script>alert(1)</script>"
  await fallback.fill(rejected)
  const invalid = direct.waitForResponse(r => r.url()===single && r.status()===422)
  await fallback.press("Control+Enter")
  await invalid
  await direct.locator("textarea[aria-invalid=true]").waitFor()
  assert.equal(await fallback.inputValue(),rejected)
  assert.deepEqual(await fallback.evaluate(el=>el.ariaDescribedByElements?.map(node=>node.innerText)),["Enter a valid message."])
  await fallback.fill(saved.replace("Hello","Welcome"))
  await fallback.press("Control+Enter")
  await direct.locator("article").filter({hasText:"Welcome"}).waitFor()
  await direct.locator("article s").filter({hasText:"Claude"}).waitFor()
  for (const [width,colorScheme] of [[375,"dark"],[1280,"light"]]) {
    await direct.setViewportSize({width,height:width===375?720:844})
    await direct.emulateMedia({colorScheme})
    await direct.goto(single+"/edit")
    const body = direct.locator("lexxy-editor:not([inert]) [contenteditable=true]")
    await body.locator(".lexxy-content__strikethrough").filter({hasText:"Claude"}).waitFor({timeout:5000})
    assert.equal(await body.evaluate(el=>document.activeElement===el),true)
    assert.equal(await direct.evaluate(()=>document.documentElement.scrollWidth),width)
    if (process.env.ONCE_CAPTURE) await direct.screenshot({animations:"disabled",path:process.env.ONCE_CAPTURE+"editone-"+width+".png"})
    if (width===375) {
      await body.press("End")
      await body.pressSequentially(" :camp")
      const suggestion = direct.locator(".lexxy-prompt-menu__item").filter({hasText:":campfire:"})
      await suggestion.waitFor()
      await body.press("Escape")
      await suggestion.waitFor({state:"hidden"})
      assert.equal(direct.url(),single+"/edit")
    }
    await body.press(width===375?"Escape":"Control+Enter")
    await direct.waitForURL(single,{timeout:5000})
    await direct.locator("article s").filter({hasText:"Claude"}).waitFor()
  }
  await field.pressSequentially("Unsaved")
  await direct.goto(original)
  const anchored = direct.locator("#composer [contenteditable=true]")
  await anchored.filter({hasText:"Unsaved"}).waitFor()
  assert.ok(await anchored.evaluate(node => document.activeElement !== node))
  await direct.close()
  tab.once("dialog", dialog => dialog.dismiss())
  await messageAction(formatted, "Reply")
  await restored("Unsaved")
  tab.once("dialog", dialog => dialog.accept())
  await messageAction(formatted, "Reply")
  await field.locator("blockquote").filter({hasText:"Claude"}).waitFor()
  await field.pressSequentially("Agreed")
  await field.press("Enter")
  const reply = tab.locator("article").filter({hasText:"Agreed"})
  await reply.locator("blockquote").filter({hasText:"World!"}).waitFor()
  assert.equal(await reply.locator("blockquote s").textContent(),"Claude")
  assert.equal(await reply.locator("cite").textContent(),"Ada #")
  assert.equal(await reply.locator("cite a").getAttribute("href"),original)
  assert.equal(await reply.locator("cite a").getAttribute("target"),"_top")
  const citation = await context.newPage()
  await citation.goto(new URL(await reply.getByText("View message").getAttribute("href"),url).href)
  await citation.locator("cite a").click()
  await citation.waitForURL(original)
  await citation.locator("[data-connected]").waitFor({state:"attached"})
  await citation.close()
  await empty()
} finally {
  await browser.close()
}
