import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const context = await browser.newContext()
  context.setDefaultTimeout(5000)
  context.on("page", page => {
    page.on("pageerror", e => console.error(e))
    page.on("response", r => {if(r.status() >= 400) console.error(r.status(),r.url())})
  })
  const page = await context.newPage()
  await page.goto(process.argv[2])
  for (const width of [390, 1280]) {
    await page.setViewportSize({width, height: 850})
    const card = await page.locator(".nametag").boundingBox()
    assert.ok(card.x >= 0 && card.x + card.width <= width + 1)
    assert.ok(await page.locator(".nametag__lanyard").evaluate(image => image.naturalWidth > 0))
    if (process.env.ONCE_CAPTURE) await page.screenshot({path: process.env.ONCE_CAPTURE + width + ".png"})
  }
  await page.locator("summary").first().click()
  assert.equal(await page.locator("details[open] dd").count(), 7)
  await page.keyboard.press("Escape")
  assert.equal(await page.locator("details[open]").count(), 0)
  await page.getByLabel("Name").fill("Ada")
  await page.getByLabel("Email address").fill("ada@example.org")
  await page.getByLabel("Password").fill("secret123456")
  await page.getByRole("button", {name:"Save"}).click()
  await page.waitForSelector("[data-connected]", {state: "attached"})
  const invite = await context.newPage()
  await invite.goto(new URL("/account/edit", page.url()).href)
  await invite.getByLabel("Verify email addresses on signup").check()
  await invite.getByRole("button",{name:"Save settings"}).click()
  await invite.waitForLoadState()
  const link = await invite.locator("#invite_url").getAttribute("href")
  const guest = await browser.newContext()
  guest.setDefaultTimeout(5000)
  const other = await guest.newPage()
  await other.goto(new URL(link, page.url()).href)
  await other.getByLabel("Email address").fill("grace@example.org")
  await other.getByRole("button",{name:"Send verification link"}).click()
  await other.getByText("Check your email for a link to finish signing up.").waitFor()
  const mail = await guest.request.get(process.argv[3])
  assert.ok(mail.ok())
  await other.goto(new URL(await mail.text(),page.url()).href)
  await other.getByText("grace@example.org").waitFor()
  await other.getByLabel("Name").fill("Grace")
  await other.getByLabel("Password").fill("different secret")
  await other.getByRole("button", {name:"Save"}).click()
  await other.waitForSelector("[data-connected]", {state: "attached"})
  await page.getByRole("textbox", {name:"Message"}).fill("<strong>Hello</strong><script>throw 'unsafe'</script>")
  await page.getByRole("button", {name:"Send"}).click()
  for (const tab of [other,page]) {
    await tab.locator("article").getByText("Hello").waitFor()
    assert.equal(await tab.locator("article").count(),1)
    assert.equal(await tab.locator("article script").count(),0)
    assert.equal(await tab.locator(".message__author").textContent(),"Ada")
  }
  await page.getByRole("link",{name:"View message"}).click()
  await page.getByRole("link",{name:"Edit message"}).click()
  await page.getByLabel("Message").fill("Edited <em>live</em>")
  await page.getByRole("button",{name:"Save message"}).click()
  await other.locator("article em").getByText("live").waitFor()
  await page.getByRole("button",{name:"Delete message"}).click()
  await other.locator("article").waitFor({state:"detached"})
  await other.reload()
  await other.waitForSelector("[data-connected]",{state:"attached"})
  assert.equal(await other.locator("article").count(),0)
  // Once's catching_up_test.rb misses 45 posts, more than one page.
  // Hold the module until after the initial HTML but before subscribing.
  await page.waitForSelector("[data-connected]",{state:"attached"})
  const post = async text => page.evaluate(async body => {
    const form = document.querySelector('form[action$="/messages"]')
    const fields = new URLSearchParams(new FormData(form))
    fields.set("message[body]",body)
    const response = await fetch(form.action, {
      method:"POST", body:fields, headers:{Accept:"text/vnd.turbo-stream.html"}
    })
    if (!response.ok) throw new Error("message rejected: " + response.status)
    await response.text()
  },text)
  await post("Anchor")
  await other.getByText("Anchor").waitFor()
  let resume
  const held = new Promise(resolve => { resume = resolve })
  let pause
  const paused = new Promise(resolve => { pause = resolve })
  await other.route("**/assets/room.js",async route => {
    pause()
    await held
    await route.continue()
  },{times:1})
  const loading = other.reload({timeout:15000})
  await paused
  try {
    for (let i=0;i<45;i++) await post("Missed " + i)
  } finally {
    resume()
  }
  await loading
  await other.waitForSelector("[data-connected]",{state:"attached"})
  const actual = await other.locator("article [dir=auto]").allTextContents()
  assert.deepEqual(actual,["Anchor", ...Array.from({length:45},(_,i)=>"Missed " + i)])
  await other.getByRole("link", {name:"Account"}).click()
  await other.getByRole("link", {name:"Edit profile"}).click()
  await other.getByLabel("Bio").fill("Hello <friends>")
  const avatar = await other.evaluate(() => {
    const canvas = document.createElement("canvas")
    canvas.width = canvas.height = 8
    return canvas.toDataURL().split(",")[1]
  })
  await other.getByLabel("Avatar").setInputFiles({name:"portrait.png", mimeType:"image/png", buffer:Buffer.from(avatar,"base64")})
  await other.getByRole("button",{name:"Save profile"}).click()
  await other.getByAltText("Your avatar").evaluate(image => image.decode())
  assert.equal(await other.getByLabel("Bio").inputValue(),"Hello <friends>")
  await other.getByRole("button",{name:"Remove avatar"}).click()
  await other.getByAltText("Your avatar").waitFor({state:"detached"})

  await other.goto(new URL("/rooms/1", page.url()).href)
  const sidebar = other.getByRole("navigation",{name:"Rooms"})
  await sidebar.getByText("All Talk").waitFor()
  await page.getByRole("link",{name:"New open room"}).click()
  await page.getByLabel("Room name").fill("Library")
  await page.getByRole("button",{name:"Save room"}).click()
  await sidebar.getByText("Library").click()
  await other.getByRole("heading",{name:"Library"}).waitFor()
  await page.locator('[data-room="2"]').filter({hasText:"Library"}).getByText("Edit as closed").click()
  await page.getByLabel("Grace").uncheck()
  await page.getByRole("button",{name:"Save room"}).click()
  await other.waitForURL("**/rooms/1")
  await sidebar.getByText("All Talk").waitFor()
  assert.equal(await sidebar.getByText("Library").count(),0)

  await page.locator('[data-room="2"]').filter({hasText:"Library"}).getByText("Edit as open").click()
  await page.getByRole("button",{name:"Save room"}).click()
  await sidebar.getByText("Library").click()
  await other.locator('[data-stream][data-connected][data-room="2"]').waitFor({state:'attached'})
  await page.locator('[data-room="2"]').filter({hasText:"Library"}).getByText("Edit as open").click()
  const remove = page.getByRole("button",{name:"Delete room"})
  page.once("dialog", dialog => dialog.dismiss())
  await remove.click()
  await remove.waitFor()
  page.once("dialog", dialog => dialog.accept())
  await remove.click()
  await page.waitForURL("**/rooms/1")
  await other.waitForURL("**/rooms/1")
  await sidebar.getByText("All Talk").waitFor()
  assert.equal(await sidebar.getByText("Library").count(),0)
} finally {
  await browser.close()
}
