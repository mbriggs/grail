import {messageAction} from "./actions.mjs"
import {openEditor} from "./editor.mjs"
import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, token] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const {tab,room,field} = await openEditor(browser,url,token)
  for (const [width,height,block] of [[1280,720,"start"],[390,430,"end"]]) {
    await tab.setViewportSize({width,height})
    await tab.emulateMedia({reducedMotion:width === 390 ? "reduce" : "no-preference"})
    await room(1)
    const post = tab.locator("article").filter({hasText:"Post 12"})
    await post.evaluate((node,block) => node.scrollIntoView({block}),block)
    await messageAction(post,"Edit message")
    await post.locator("lexxy-editor [contenteditable=true]").waitFor()
    const editor = post.locator(".message__body-content--editing")
    await tab.waitForFunction(() => {
      const box = document.querySelector(".message__body-content--editing").getBoundingClientRect()
      return Math.abs(box.y + box.height/2 - innerHeight/2) < 40
    })
    const box = await editor.boundingBox()
    if (process.env.ONCE_CAPTURE) await tab.screenshot({path:process.env.ONCE_CAPTURE+"center-"+width+".png"})
    assert.ok(box.y > 55 && box.y + box.height < (await field.boundingBox()).y)
  }
} finally {
  await browser.close()
}
