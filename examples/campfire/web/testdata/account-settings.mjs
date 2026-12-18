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
  const fields = [
    setting("Must be admin to create new rooms"), setting("Voice notes"),
    setting("Must be admin to add custom emoji"), setting("Verify email addresses on signup")
  ]
  const expected = [false,true,false,false]
  const check = async () => {
    assert.deepEqual(await Promise.all(fields.map(field=>field.isChecked())),expected)
    assert.equal(await name.inputValue(),"Our chat")
  }
  const back = page.getByRole("link",{name:"Back",exact:true})
  await back.focus()
  await page.keyboard.press("Shift+Tab")
  const skip = page.getByRole("link",{name:"Skip to main content"})
  assert.ok(await skip.evaluate(link => link === document.activeElement && link.getBoundingClientRect().left >= 0))
  await page.keyboard.press("Enter")
  await page.keyboard.press("Tab")
  assert.ok(await page.evaluate(() => document.activeElement.closest(".panel") !== null))
  await name.fill("Our chat")
  await check()
  const seen = new Set()
  // Walk all 16 combinations, changing just one setting per submission.
  for (const index of [0,1,0,2,0,1,0,3,0,1,0,2,0,1,0,3,0,1]) {
    const field = fields[index]
    const previous = await field.elementHandle()
    const key = await field.getAttribute("name")
    const saving = page.waitForRequest(r=>r.method()==="POST" && r.url()===url+"/account")
    await field.press("Space")
    expected[index] = !expected[index]
    const values = new URLSearchParams((await saving).postData())
    assert.deepEqual(values.getAll(key),expected[index] ? ["0","1"] : ["0"])
    await page.waitForFunction(node => !node.isConnected, previous)
    await check()
    seen.add(expected.join())
    if (index===0) {
      await page.keyboard.press("Tab")
      assert.ok(await fields[1].evaluate(node=>node===document.activeElement),"Tab should advance to Voice notes")
    }
  }
  assert.equal(seen.size,16)
  await page.getByRole("button",{name:"Save name"}).click()
  await page.waitForLoadState()
  await page.reload()
  await check()
  const directory = page.locator("#people_1")
  assert.deepEqual(await directory.locator(":scope > ul, :scope > hr").evaluateAll(nodes =>
    nodes.map(node => node.tagName === "HR" ? node.className : node.querySelector("strong").textContent)),
    ["Ada","separator full-width","<em>Kevin</em>"])
} finally {
  await browser.close()
}
