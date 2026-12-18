import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, token] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage({viewport:{width:390,height:844}})
  page.setDefaultTimeout(5000)
  await page.context().addCookies([{url,name:"session_token",value:token}])
  await page.goto(url+"/account/edit")
  const name = page.getByLabel("Account name", {exact:true})
  const setting = label => page.getByRole("checkbox", {name:label})
  const rooms = setting("Must be admin to create new rooms")
  const voice = setting("Voice notes")
  assert.equal(await rooms.isChecked(), false)
  assert.equal(await voice.isChecked(), true)
  assert.equal(await setting("Verify email addresses on signup").isChecked(), false)
  await name.fill("Our chat")
  for (const field of [rooms, voice]) {
    const previous = await field.elementHandle()
    await field.press("Space")
    await page.waitForFunction(node => !node.isConnected, previous)
    assert.equal(await name.inputValue(), "Our chat")
    assert.equal(await rooms.isChecked(), true)
  }
  assert.equal(await voice.isChecked(), false)
  await page.getByRole("button",{name:"Save name"}).click()
  await page.waitForLoadState()
  await page.reload()
  assert.equal(await name.inputValue(), "Our chat")
  assert.equal(await rooms.isChecked(), true)
  assert.equal(await voice.isChecked(), false)
  const directory = page.locator("#people_1")
  assert.deepEqual(await directory.locator(":scope > ul, :scope > hr").evaluateAll(nodes =>
    nodes.map(node => node.tagName === "HR" ? node.className : node.querySelector("strong").textContent)),
    ["Ada","separator full-width","<em>Kevin</em>"])
} finally {
  await browser.close()
}
