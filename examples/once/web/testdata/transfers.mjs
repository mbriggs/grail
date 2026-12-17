import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url,admin] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const context = await browser.newContext({permissions:["clipboard-write","clipboard-read"]})
  await context.addCookies([{url,name:"session_token",value:admin}])
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.addInitScript(()=>Object.defineProperty(navigator,"share",{value:async data=>window.shared=data}))
  const check = async (kind,link) => {
    await page.getByText("Copy "+kind,{exact:true}).click()
    await page.getByText("Copied",{exact:true}).waitFor()
    assert.ok(await page.evaluate(()=>navigator.clipboard.readText())===link)
    await page.getByText("Share "+kind,{exact:true}).click()
    assert.ok(await page.evaluate(()=>window.shared.url)===link)
    const qr = page.locator("[data-qr]")
    assert.ok(Buffer.from((await qr.getAttribute("href")).split("/").pop(),"base64url").toString()===link)
    await qr.click()
    await page.locator("dialog img").evaluate(image=>image.decode())
    await page.getByRole("button",{name:"Close",exact:true}).click()
    await page.locator("dialog").waitFor({state:"detached"})
  }
  await page.goto(url+"/account/edit")
  await check("join link",await page.locator("#invite_url").evaluate(a=>a.href))
  await page.goto(url+"/users/me/profile")
  await check("auto-login link",await page.locator("#session_transfer_url").inputValue())
  await page.goto(url+"/users/2")
  const target = await page.locator("#session_transfer_url").inputValue()
  const guest = await browser.newContext()
  const other = await guest.newPage()
  other.setDefaultTimeout(5000)
  await other.goto(target,{waitUntil:"commit"})
  await other.waitForURL(url+"/rooms/*")
  await other.goto(url+"/session")
  await other.getByText("Signed in as pat@example.org").waitFor()
  await page.goto(url+"/session")
  await page.getByText("Signed in as ada@example.org").waitFor()
} finally {
  await browser.close()
}
