import {messageAction} from "./actions.mjs"
import {openEditor} from "./editor.mjs"
import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"

const [url, token] = process.argv.slice(2)
const browser = await launch()
try {
  const {tab,room} = await openEditor(browser,url,token)
  await room(1)
  const post = tab.locator("article").filter({hasText:"Post 12"})
  await messageAction(post,"New boost")
  const input = post.getByRole("combobox",{name:"Add a boost"})
  const menu = post.getByRole("listbox")
  const items = menu.getByRole("option")
  // Suggestions may open before the keyboard finishes resizing the room.
  await tab.setViewportSize({width:390,height:844})
  await input.evaluate(node => node.scrollIntoView({block:"center"}))
  await input.fill(":camp")
  await items.nth(1).waitFor()
  assert.ok((await menu.boundingBox()).y > (await input.boundingBox()).y)
  await tab.setViewportSize({width:390,height:430})
  await tab.waitForFunction(() => innerHeight === 430)
  await tab.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
  const resized = await menu.boundingBox()
  const keyboardTop = (await tab.locator("#composer").boundingBox()).y
  assert.ok(resized.y >= 0 && resized.y + resized.height <= keyboardTop, JSON.stringify({resized,keyboardTop}))
  await input.clear()
  for (const [width,height,block] of [[1280,844,"start"],[390,430,"end"]]) {
    await tab.setViewportSize({width,height})
    await input.evaluate((node,block) => node.scrollIntoView({block}),block)
    await input.fill(":camp")
    await items.nth(1).waitFor()
    const list = await menu.boundingBox()
    const box = await input.boundingBox()
    const composer = await tab.locator("#composer").boundingBox()
    assert.ok(list.y >= 0 && list.y + list.height <= composer.y, JSON.stringify({list,box,composer}))
    assert.equal(list.y > box.y, block === "start")
    const [first,last] = await items.evaluateAll(nodes => nodes.map(node => node.id))
    for (const [key,id] of [["ArrowUp",first],["ArrowDown",last],["ArrowDown",last],["ArrowUp",first]]) {
      await input.press(key)
      assert.equal(await input.getAttribute("aria-activedescendant"),id)
    }
    await input.press("Escape")
    assert.equal(await input.inputValue(),":camp")
    assert.equal(await input.getAttribute("aria-expanded"),"false")
    await input.clear()
  }
  // A suggestion belongs to the token at the caret. Moving away must
  // leave the draft alone and let Tab move focus to the submit button.
  await input.fill("Yes :ca")
  await items.nth(1).waitFor()
  await input.press("ArrowLeft")
  assert.equal(await input.evaluate(node=>node.selectionStart),6)
  await input.press("Tab")
  assert.equal(await input.inputValue(),"Yes :ca")
  assert.equal(await input.getAttribute("aria-expanded"),"false")
  assert.ok(await post.getByRole("button",{name:"Submit",exact:true}).evaluate(node=>node===document.activeElement))
  await input.fill("OK :ca")
  await items.nth(1).waitFor()
  await input.evaluate(node=>node.setSelectionRange(0,2))
  await menu.waitFor({state:"hidden"})
  assert.equal(await input.inputValue(),"OK :ca")
  await input.fill("OK :cam")
  await items.nth(1).waitFor()
  await input.press("Tab")
  assert.equal(await input.inputValue(),"OK :campfire:")
  await input.press("Escape")
  await input.waitFor({state:"detached"})
  assert.equal(tab.url(),url+"/rooms/1")
  await post.waitFor()
} finally {
  await browser.close()
}
