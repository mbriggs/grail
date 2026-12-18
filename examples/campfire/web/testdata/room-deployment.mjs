import {openEditor} from "./editor.mjs"
import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url,token] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const {tab,room,field,restored} = await openEditor(browser,url,token)
  await room(1)
  await field.pressSequentially("Draft before deployment")
  assert.equal(await tab.evaluate(() => window.newPlayer), undefined)
  assert.equal((await tab.request.post(url+"/deploy")).status(), 204)
  await tab.locator('#rooms a[href="/rooms/2"]').click()
  await tab.locator("#messages_room_2[data-connected]").waitFor({state:"attached"})
  assert.equal(await tab.evaluate(() => window.newPlayer), true)
  await tab.locator('#rooms a[href="/rooms/1"]').click()
  await restored("Draft before deployment")
} finally {
  await browser.close()
}
