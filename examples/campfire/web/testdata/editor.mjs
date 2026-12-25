import {privateClipboard} from "../../testdata/browser.mjs"
import assert from "node:assert/strict"

export async function openEditor(browser, url, ada) {
  const context = await browser.newContext({viewport:{width:1280,height:844}})
  context.setDefaultTimeout(5000)
  await privateClipboard(context)
  const login = value => context.addCookies([{url, name:"session_token", value}])
  await login(ada)
  const tab = await context.newPage()
  tab.on("pageerror", err => console.error(err))
  const field = tab.locator("#composer [contenteditable=true]")
  const room = async id => {
    await tab.goto(url + "/rooms/" + id)
    await tab.waitForSelector("[data-connected]", {state:"attached"})
    await field.waitFor()
  }
  const restored = async text => {
    await field.filter({hasText:text}).waitFor()
    assert.equal(await field.textContent(), text)
  }
  const empty = () => tab.waitForFunction(() => document.querySelector("lexxy-editor")?.isBlank)
  return {context,login,tab,field,room,restored,empty}
}
