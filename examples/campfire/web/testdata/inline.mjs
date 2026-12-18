import assert from "node:assert/strict"
import {createRequire} from "node:module"
import {openEditor} from "./editor.mjs"
import {messageAction} from "./actions.mjs"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url,token] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const {tab,field,room} = await openEditor(browser,url,token)
  await room(1)
  async function pick(query,label) {
    await field.pressSequentially(query)
    await tab.locator(".lexxy-prompt-menu__item:visible").first().filter({hasText:label}).waitFor()
    await field.press("Tab")
  }
  const name = "<em>Kevin</em>"
  const mention = ".mention"
  const slots = editor => editor.evaluate(node => {
    const body = new FormData(node.closest("form")).get("message[body]")
    if (!body || /contenteditable/i.test(body)) throw new Error("bad message body")
    const doc = new DOMParser().parseFromString(body,"text/html")
    return Array.from(doc.querySelectorAll("action-text-attachment"), el => el.getAttribute("sgid"))
  })

  await pick("@Kev",name)
  await field.locator(mention).waitFor()
  assert.equal(await field.locator(mention).evaluate(el => el.isContentEditable),false)
  const standalone = await slots(field)
  assert.equal(standalone.length,1)
  const [user] = standalone
  assert.ok(user)
  await field.press("Enter")
  const posts = tab.locator("article")
  await posts.first().locator(mention).waitFor()
  assert.equal(await posts.first().locator(mention).textContent(),name)
  await field.pressSequentially("Hello ")
  await pick("@Kev",name)
  await pick(" :wav",":wave:")
  await pick(" @Kev",name)
  await field.locator(mention).nth(1).waitFor()
  const original = await slots(field)
  assert.equal(original.length,3)
  assert.equal(original[0],user)
  assert.match(original[1],/^emoji\./)
  assert.equal(original[2],user)
  await field.press("Enter")
  await posts.nth(1).locator(mention).nth(1).waitFor()
  await room(1)
  const post = posts.nth(1)
  await messageAction(post,"Edit message")
  const edit = post.locator("lexxy-editor [contenteditable=true]")
  await edit.locator(mention).nth(1).waitFor()
  assert.deepEqual(await slots(edit),original)
  // Select the attachment itself. Backspace at a caret may just select it.
  await edit.locator(mention).nth(1).click()
  const selected = edit.locator("action-text-attachment.node--selected .mention")
  await selected.waitFor()
  assert.deepEqual(await slots(edit),original)
  await edit.press("Backspace")
  assert.deepEqual(await slots(edit),original.slice(0,2))
  await edit.press("ControlOrMeta+z")
  assert.deepEqual(await slots(edit),original)
  // Undo also restores the node selection. Return to text before Home.
  await edit.press("ArrowRight")
  await selected.waitFor({state:"detached"})
  await edit.press("Home")
  await edit.pressSequentially("Edited ")
  await edit.press("Control+Enter")
  await edit.waitFor({state:"detached"})
  await room(1)
  assert.match(await post.textContent(),/Edited Hello/)
  assert.deepEqual(await post.locator(mention).allTextContents(),[name,name])
  assert.equal(await post.locator('img.custom-emoji[alt=":wave:"]').count(),1)
  assert.equal(await post.locator("[sgid],em").count(),0)
  await messageAction(post,"Edit message")
  await edit.locator(mention).nth(1).waitFor()
  assert.deepEqual(await slots(edit),original)
} finally {
  await browser.close()
}
