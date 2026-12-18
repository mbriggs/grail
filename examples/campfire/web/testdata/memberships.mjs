import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, token] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const context = await browser.newContext({viewport:{width:390,height:844}})
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.context().addCookies([{url,name:"session_token",value:token}])
  const profile = url+"/users/me/profile"
  const requests = []
  page.on("request", request => {
    if (request.url().endsWith("/involvement")) requests.push(request.method())
  })
  await page.goto(profile)
  assert.equal(await page.locator("link[rel=manifest]").getAttribute("href"), "/webmanifest.json")
  assert.equal(await page.locator(".pwa__instructions").count(), 0)
  const menu = page.getByRole("list",{name:"Room notifications"})
  const names = ["All Talk","HQ","<em>Kevin</em>"]
  assert.deepEqual(await menu.getByRole("link").allTextContents(),names)
  assert.deepEqual(requests,[])
  const row = name => menu.locator("li").filter({has:page.getByRole("link",{name,exact:true})})
  const labels = {
    mentions:"Notifying about @ mentions",
    everything:"Notifying about all messages",
    nothing:"Notifications are off",
    invisible:"Notifications are off and room invisible in sidebar"
  }
  const button = (room,mode) => row(room).getByRole("button",{name:labels[mode],exact:true})
  for (const width of [390,1280]) {
    await page.setViewportSize({width,height:844})
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth <= innerWidth))
    const camera = await page.locator(".avatar__form .btn").first().boundingBox()
    assert.ok(Math.abs(camera.width-camera.height) < 1)
    const portrait = await page.locator("#preview").boundingBox()
    assert.ok(Math.abs(portrait.x+portrait.width/2-width/2) < 1)
    if (process.env.ONCE_CAPTURE) {
      await page.locator(".avatar__form").screenshot({path:process.env.ONCE_CAPTURE+"avatar-"+width+".png"})
      await row("All Talk").screenshot({path:process.env.ONCE_CAPTURE+"membership-"+width+".png"})
    }
  }
  await page.getByLabel("Bio",{exact:true}).fill("unsaved profile")
  // A bell in another tab must show the saved setting before the next click.
  const room = await context.newPage()
  room.setDefaultTimeout(5000)
  const reads = []
  room.on("request", r => {
    if (r.url().endsWith("/involvement")) reads.push(r.method())
  })
  await room.goto(url+"/rooms/1")
  const bell = mode => room.getByRole("button",{name:labels[mode],exact:true})
  await bell("mentions").waitFor()
  assert.deepEqual(reads,[])
  await button("All Talk","mentions").click()
  await bell("everything").waitFor()
  assert.deepEqual(reads,["GET"])
  for (const [before, after] of [["everything","nothing"],["nothing","invisible"],["invisible","mentions"]]) {
    await bell(before).click()
    await button("All Talk",after).waitFor()
    assert.equal(await page.getByLabel("Bio",{exact:true}).inputValue(),"unsaved profile")
  }
  await room.close()
  for (const [room, states] of [
    ["All Talk",["mentions","everything","nothing","invisible","mentions","everything","nothing","invisible"]],
    ["HQ",["invisible","mentions"]],
    [names[2],["everything","nothing","everything","nothing"]]
  ]) {
    for (let i=1;i<states.length;i++) {
      await button(room,states[i-1]).click()
      await button(room,states[i]).waitFor()
      assert.equal(page.url(),profile)
      assert.equal(await page.getByLabel("Bio",{exact:true}).inputValue(),"unsaved profile")
    }
  }
  await page.reload()
  await button("All Talk","invisible").waitFor()
  await button("HQ","mentions").waitFor()
  await button(names[2],"nothing").waitFor()
  assert.equal(await page.getByLabel("Bio",{exact:true}).inputValue(),"")
  await row("HQ").getByRole("link").click()
  await page.waitForURL(url+"/rooms/2")

  await page.setExtraHTTPHeaders({"User-Agent":"Chrome/130 Safari/537.36 Edg/130"})
  await page.goto(profile)
  await page.locator(".pwa__instructions summary").click()
  const install = page.getByRole("button", {name:"Install now"})
  assert.equal(await install.isVisible(), false)
  const offer = () => page.evaluate(() => {
    const event = new Event("beforeinstallprompt", {cancelable:true})
    event.prompt = () => window.prompts = (window.prompts || 0) + 1
    return !window.dispatchEvent(event)
  })
  assert.ok(await offer())
  await install.click()
  assert.equal(await page.evaluate(() => window.prompts), 1)
  assert.equal(await install.isVisible(), false)
  assert.ok(await offer())
  await page.evaluate(() => window.dispatchEvent(new Event("appinstalled")))
  assert.equal(await install.isVisible(), false)
} finally {
  await browser.close()
}
