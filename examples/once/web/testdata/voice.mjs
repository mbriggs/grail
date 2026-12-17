import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url,token] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const context = await browser.newContext({viewport:{width:390,height:844}})
  await context.addCookies([{url,name:"session_token",value:token}])
  const page = await context.newPage()
  page.setDefaultTimeout(8000)
  const errors = []
  page.on("pageerror", error => errors.push(error))
  await page.addInitScript(() => {
    // Force the duration repair path even on browsers with MP4 support.
    const supports = MediaRecorder.isTypeSupported.bind(MediaRecorder)
    MediaRecorder.isTypeSupported = type => type === "audio/webm" && supports(type)
    // Supply a real MediaStream without depending on a host audio device.
    const source = new AudioContext()
    const tone = source.createOscillator()
    tone.start()
    window.tracks = []
    window.calls = 0
    navigator.mediaDevices.getUserMedia = async options => {
      window.calls++
      if (window.deny) throw new DOMException("Denied","NotAllowedError")
      if (!options.audio) throw new Error("Expected audio")
      await source.resume()
      const output = source.createMediaStreamDestination()
      tone.connect(output)
      const stream = output.stream
      tracks.push(...stream.getTracks())
      if (window.delay) await new Promise(resolve => window.allow = resolve)
      return stream
    }
  })
  await page.goto(url+"/rooms/1")
  const button = name => page.getByRole("button",{name,exact:true})
  const record = button("Record a voice note")
  const stop = button("Stop recording")
  const send = button("Send")
  const editor = page.locator("#composer [contenteditable=true]")
  const drafts = page.locator("#picked-files")
  const posted = page.locator("article campfire-audio")
  const released = () => page.waitForFunction(() => tracks.every(track => track.readyState === "ended"))
  await page.evaluate(()=>window.deny = true)
  await record.click()
  await page.getByText("Campfire can't use your microphone.").waitFor()
  await page.evaluate(()=>{ window.deny = false; window.delay = true })
  await record.dblclick()
  await page.waitForFunction(()=>!!window.allow)
  assert.equal(await page.evaluate(()=>calls),2)
  await page.evaluate(()=>{ window.delay = false; allow() })
  await page.locator("#recording time").filter({hasText:"0:02"}).waitFor()
  assert.ok((await page.locator("#recording canvas").boundingBox()).width > 0)
  if (process.env.ONCE_CAPTURE) await page.screenshot({path:process.env.ONCE_CAPTURE+"record-390.png"})
  await stop.click()
  await released()
  await drafts.getByRole("button",{name:"Play Voice note.webm"}).click()
  await drafts.getByRole("button",{name:"Pause Voice note.webm"}).click()
  assert.equal(await posted.count(),0)
  await send.click()
  await posted.first().waitFor()
  await page.waitForFunction(() => {
    const seconds = document.querySelector("article audio").duration
    return seconds >= 1.9 && seconds < 5
  })
  assert.equal(await drafts.locator("audio").count(),0)
  await posted.first().getByRole("button",{name:"Play Voice note.webm"}).click()
  await page.waitForFunction(() => document.querySelector("article audio").currentTime > 0)
  await posted.first().getByRole("button",{name:"Pause Voice note.webm"}).click()
  await record.click()
  await page.locator("#recording time").filter({hasText:"0:01"}).waitFor()
  await editor.fill("Listen to this")
  await send.click()
  await posted.nth(1).waitFor()
  await page.locator("article").getByText("Listen to this").waitFor()
  await released()
  assert.equal(await page.locator("article").count(),3)
  await record.click()
  await stop.waitFor()
  await page.locator("#recording time").filter({hasText:"0:01"}).waitFor()
  await page.locator("#record").evaluate(button => button.form.inert = true)
  await released()
  await page.locator("#record").evaluate(button => button.form.inert = false)
  await button("Remove Voice note.webm").click()
  assert.equal(await drafts.locator("audio").count(),0)
  await record.click()
  await stop.waitFor()
  await page.evaluate(()=>dispatchEvent(new PageTransitionEvent("pagehide")))
  await released()
  await record.waitFor()
  assert.equal(await drafts.locator("audio").count(),0)
  await page.evaluate(()=>{ window.allow = null; window.delay = true })
  await record.click()
  await page.waitForFunction(()=>!!window.allow)
  await page.evaluate(()=>{ dispatchEvent(new PageTransitionEvent("pagehide")); allow() })
  await released()
  assert.equal(await stop.count(),0)
  assert.deepEqual(errors,[])
} finally {
  await browser.close()
}
