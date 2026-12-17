import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url,token,worker] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const context = await browser.newContext({viewport:{width:390,height:844}})
  await context.addCookies([{url,name:"session_token",value:token}])
  const page = await context.newPage()
  page.setDefaultTimeout(8500)
  const errors = []
  page.on("pageerror", error => errors.push(error))
  const path = url + "/account/imports"
  const choose = async data => {
    await page.locator("#import button[hidden]").waitFor({state:"attached"})
    await page.locator("#import input[type=file]").setInputFiles({
      name:"history.json",mimeType:"application/json",buffer:Buffer.from(data)
    })
  }
  const poll = async () => assert.equal((await context.request.post(worker)).status(),200)
  await page.goto(url + "/account/edit")
  await page.getByText("Import from Slack or Discord").click()
  await page.waitForURL(path + "/new")
  assert.equal(await page.locator("h1 a").getAttribute("href"),"/account/edit")
  await page.route(path, route => route.fulfill({status:503}), {times:1})
  await choose("bad")
  await page.getByText(/Upload failed/).waitFor()
  await choose("bad")
  await page.waitForURL(path + "/1")
  await page.getByText(/Reading the export/).waitFor()
  await page.locator("[role=status][data-connected]").waitFor()
  await poll()
  await page.getByText(/isn't a Slack or Discord export/).waitFor()
  await page.getByRole("button",{name:"Try again"}).click()
  await page.getByText(/Reading the export/).waitFor()
  await page.locator("[role=status][data-connected]").waitFor()
  await poll()
  await page.getByText("Try another export").click()
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),true)
  await choose(JSON.stringify({channel:{id:"100",name:"Workshop"},messages:[
    {id:"27",author:{id:"8",name:"Lee"},timestamp:"2024-03-01T09:01:00Z",content:"Shipped today"}
  ]}))
  await page.waitForURL(path + "/2")
  await page.locator("[role=status][data-connected]").waitFor()
  await poll()
  await page.waitForURL(url + "/rooms/1")
  await page.goto(url + "/rooms/3")
  await page.getByText("Shipped today",{exact:true}).first().waitFor()
  await page.goto(url + "/account/users")
  await page.getByRole("link",{name:"Lee",exact:true}).click()
  const link = await page.locator("#session_transfer_url").inputValue()
  const guest = await browser.newPage()
  guest.on("pageerror", error => errors.push(error))
  guest.setDefaultTimeout(8500)
  await guest.goto(link,{waitUntil:"commit"})
  await guest.waitForURL(url + "/rooms/*")
  await guest.goto(url + "/session")
  await guest.getByText("Signed in as Lee",{exact:true}).waitFor()
  await guest.getByText("Edit profile").click()
  assert.equal(await guest.getByLabel("Email address").inputValue(),"")
  await guest.getByLabel("Bio").fill("From Discord")
  await guest.getByRole("button",{name:"Save profile"}).click()
  await guest.reload()
  assert.equal(await guest.getByLabel("Bio").inputValue(),"From Discord")
  assert.deepEqual(errors,[])
} finally {
  await browser.close()
}
