import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"

const [url, inbox] = process.argv.slice(2)
const browser = await launch()
try {
  const page = await browser.newPage({javaScriptEnabled:false, viewport:{width:375,height:812}})
  page.setDefaultTimeout(5000)
  const request = async () => {
    await page.getByLabel("Email address").fill("ada@example.org")
    await page.getByRole("button", {name:"Email me a link"}).click()
    await page.getByRole("status").filter({hasText:"Check your email"}).waitFor()
    const mail = await page.request.post(inbox)
    assert.equal(mail.status(),200)
    return new URL(await mail.text(),url).href
  }
  await page.goto(url+"/session/password_resets/new")
  const link = await request()
  await page.goto(link)
  const password = page.getByLabel("New password")
  const save = page.getByRole("button",{name:"Save and sign in"})
  // maxlength counts UTF-16 code units. bcrypt limits UTF-8 bytes.
  const limit = "é".repeat(36)
  await password.fill(limit+"a")
  const rejected = page.waitForResponse(r => r.request().method() === "POST")
  await save.click()
  assert.equal((await rejected).status(),422)
  assert.equal(await password.inputValue(),"")
  assert.equal(await page.locator("[autocomplete=username]").inputValue(),"ada@example.org")
  const alert = page.getByRole("alert")
  assert.match(await alert.innerText(),/72 bytes/)
  await page.locator(".panel").evaluate(panel => Promise.all(panel.getAnimations().map(a => a.finished)))
  const box = await alert.boundingBox()
  assert.ok(box.height > 10 && box.x >= 0 && box.x + box.width <= 375, JSON.stringify(box))

  await password.fill(limit)
  await save.click()
  await page.waitForURL("**/rooms/1")
  await page.goto(link)
  const expired = "That link has expired. Ask for a new one."
  await page.getByRole("status").filter({hasText:expired}).waitFor()
  assert.equal(await page.getByText(expired,{exact:true}).count(),1)
  assert.equal(await password.count(),0)
  const fresh = await request()
  assert.ok(fresh !== link)
  await page.goto(fresh)
  assert.equal(await password.inputValue(),"")
  assert.equal(await alert.count(),0)
} finally {
  await browser.close()
}
