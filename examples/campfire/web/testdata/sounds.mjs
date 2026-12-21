import {messageAction, nextPost} from "./actions.mjs"
import assert from "node:assert/strict"
import {launch, mutePlayback} from "../../testdata/browser.mjs"

const [url, ada, pat] = process.argv.slice(2)
const browser = await launch()
try {
  const errors = []
  async function join(value) {
    const page = await browser.newPage()
    await mutePlayback(page)
    page.setDefaultTimeout(5000)
    page.on("pageerror", error => errors.push(error))
    await page.context().addCookies([{url,name:"session_token",value}])
    await page.addInitScript(() => {
      window.attempts = []
      const play = HTMLMediaElement.prototype.play
      HTMLMediaElement.prototype.play = function() {
        window.attempts.push(this.src)
        if (window.attempts.length === 1) return Promise.reject(new DOMException("Autoplay blocked","NotAllowedError"))
        this.addEventListener("playing", () => {
          window.played = this.src
          window.quiet = this.muted
        })
        return play.call(this)
      }
    })
    await page.goto(url+"/rooms/1")
    await page.locator("[data-connected]").waitFor({state:"attached"})
    return page
  }
  const sender = await join(ada)
  const reader = await join(pat)
  const editor = sender.locator("#composer [contenteditable=true]")
  let release
  const hold = new Promise(resolve=>release=resolve)
  await nextPost(sender, "**/rooms/1/messages", async route=>{
    await hold
    await route.continue()
  })
  await editor.fill("/play bell")
  await editor.press("Enter")
  await sender.locator("#outbox").getByText("Playing bell…").waitFor()
  release()
  for (const page of [sender,reader]) {
    const bell = page.getByRole("button",{name:"Play bell"})
    await bell.waitFor()
    assert.equal(await page.locator(".sound").textContent(),"🔊🔔")
    assert.deepEqual(await page.evaluate(()=>window.attempts),[url+"/assets/bell.mp3"])
    await bell.click()
    await page.waitForFunction(()=>window.played?.endsWith("/bell.mp3"))
    assert.ok(await page.evaluate(()=>window.quiet))
  }
  await reader.reload()
  await reader.locator("[data-connected]").waitFor({state:"attached"})
  await reader.getByRole("button",{name:"Play bell"}).waitFor()
  assert.deepEqual(await reader.evaluate(()=>window.attempts),[])
  await editor.fill("/play deeper")
  await editor.press("Enter")
  await reader.locator(".sound img").evaluate(img=>img.decode())
  assert.deepEqual(await reader.evaluate(()=>window.attempts),[url+"/assets/deeper.mp3"])
  for (const width of [390,1280]) {
    await reader.setViewportSize({width,height:844})
    const image = reader.locator(".sound img")
    const box = await image.boundingBox()
    assert.ok(box.x >= 0 && box.x + box.width <= width)
    const button = reader.getByRole("button",{name:"Play deeper"})
    await button.click({trial:true})
    const hit = await button.boundingBox()
    assert.ok(hit.width >= 40 && hit.height >= 40)
    assert.ok(Math.abs((box.y + box.height/2) - (hit.y + hit.height/2)) < 1)
    if (process.env.ONCE_CAPTURE) await reader.screenshot({path:process.env.ONCE_CAPTURE+"sounds-"+width+".png"})
  }
  await editor.fill("/play Bell")
  await editor.press("Enter")
  await reader.locator("article").getByText("/play Bell",{exact:true}).waitFor()
  assert.equal(await reader.locator(".sound").count(),2)
  const delivered = sender.locator("article[data-message-id]").filter({has:sender.getByText("/play Bell",{exact:true})})
  await messageAction(delivered,"Edit message")
  const edit = sender.locator("article lexxy-editor [contenteditable=true]")
  await edit.fill("/play honk")
  await edit.press("Control+Enter")
  await reader.getByRole("button",{name:"Play honk"}).waitFor()
  assert.deepEqual(await reader.evaluate(()=>window.attempts),[url+"/assets/deeper.mp3"])
  assert.deepEqual(await sender.evaluate(()=>window.attempts.map(src=>new URL(src).pathname)),
    ["/assets/bell.mp3","/assets/bell.mp3","/assets/deeper.mp3"])
  await nextPost(sender, "**/rooms/1/messages",route=>route.fulfill({status:422}))
  await editor.fill("/play honk")
  await editor.press("Enter")
  await sender.locator(".message--failed").getByText("/play honk",{exact:true}).waitFor()
  await nextPost(sender, "**/rooms/1/messages",route=>route.fulfill({status:404}))
  await editor.fill("/play bell")
  await editor.press("Enter")
  await sender.locator(".message--failed").getByText("/play bell",{exact:true}).waitFor()
  assert.equal(await sender.evaluate(()=>window.attempts.length),3)
  assert.deepEqual(errors,[])
} finally {
  await browser.close()
}
