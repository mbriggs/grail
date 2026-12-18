import {messageAction} from "./actions.mjs"
import {openEditor} from "./editor.mjs"
import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, token] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const {tab,room} = await openEditor(browser,url,token)
  await room(1)
  const post = tab.locator("article").filter({hasText:"Post 12"})
  await messageAction(post,"New boost")
  const input = post.getByRole("combobox",{name:"Add a boost"})
  const menu = post.getByRole("listbox")
  const items = menu.getByRole("option")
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
  await input.press("Escape")
  await input.waitFor({state:"detached"})
  assert.equal(tab.url(),url+"/rooms/1")
  await post.waitFor()
} finally {
  await browser.close()
}
