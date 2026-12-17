import {cableConnection} from "./connection.mjs"
import assert from "node:assert/strict"
import {engine,launch} from "./media-browser.mjs"

const [url, token, worker] = process.argv.slice(2)
const browser = await launch()
try {
  const context = await browser.newContext()
  await context.addCookies([{url, name:"session_token", value:token}])
  const page = await context.newPage()
  page.setDefaultTimeout(8000)
  const errors = []
  page.on("pageerror", error => errors.push(error))
  await page.goto(url+"/rooms/1")
  await page.locator("#composer [contenteditable=true]").waitFor()
  const clip = await page.evaluate(async () => {
    const canvas = document.createElement("canvas")
    canvas.width = canvas.height = 64
    const drawing = canvas.getContext("2d")
    const stream = canvas.captureStream(10)
    const recorder = new MediaRecorder(stream, {mimeType:"video/webm;codecs=vp8"})
    const output = new Promise(resolve => recorder.ondataavailable = e => resolve(e.data))
    recorder.start()
    for (const color of ["red","blue","yellow"]) {
      drawing.fillStyle = color
      drawing.fillRect(0,0,64,64)
      await new Promise(resolve => setTimeout(resolve, 120))
    }
    recorder.stop()
    stream.getTracks().forEach(track => track.stop())
    return Array.from(new Uint8Array(await (await output).arrayBuffer()))
  })
  await page.locator("#files").setInputFiles([
    {name:"tone.wav", mimeType:"audio/wav", buffer:wave()},
    {name:"clip.webm", mimeType:"video/webm", buffer:Buffer.from(clip)},
    {name:"fake.mp4", mimeType:"video/mp4", buffer:Buffer.from("<script>bad()</script>")}
  ])
  await page.getByRole("button",{name:"Send",exact:true}).click()
  const audio = page.locator("campfire-audio")
  const video = page.locator("message-file video")
  const play = page.getByRole("button",{name:"Play tone.wav"})
  const download = page.getByRole("link",{name:"Download tone.wav"})
  await page.getByRole("link",{name:"Download fake.mp4"}).waitFor()
  await audio.scrollIntoViewIfNeeded()
  await audio.getByText("0:02").waitFor()
  await page.getByRole("slider",{name:"Position in tone.wav"}).press("Home")
  await audio.locator("input").evaluate(input => {
    input.value = 1
    input.dispatchEvent(new Event("input"))
  })
  await audio.getByText("0:01").waitFor()
  const paused = await audio.locator("audio").elementHandle()
  await cableConnection(page,"disconnect")
  await cableConnection(page,"connect")
  assert.ok(await paused.evaluate(node=>node.isConnected && node.currentTime===1))
  await play.click()
  await page.getByRole("button",{name:"Pause tone.wav"}).click()
  await play.waitFor()
  const original = await context.request.get(url+await download.getAttribute("href"))
  assert.deepEqual(await original.body(), wave())
  assert.equal(original.headers()["content-type"],"application/octet-stream")
  assert.equal(await video.count(),1)
  assert.equal(await video.getAttribute("preload"),"none")
  await video.evaluate(async node => { node.muted = true; await node.play(); node.pause() })
  assert.equal(await video.evaluate(node => node.videoWidth),64)
  const raw = await video.getAttribute("src")
  const source = await context.request.get(url+raw)
  assert.deepEqual(await source.body(),Buffer.from(clip))
  const preview = new URL(raw, url)
  preview.search = "?preview"
  assert.equal((await context.request.get(preview.href)).status(),404)
  for (const kind of ["audio","video"]) assert.equal((await context.request.get(worker)).status(),200,kind)
  await page.locator('video[poster][src$="?playable"]').waitFor()
  const poster = await context.request.get(url+await video.getAttribute("poster"))
  assert.equal(poster.headers()["content-type"],"image/png")
  const mp4 = url+await video.getAttribute("src")
  const range = await context.request.get(mp4,{headers:{Range:"bytes=4-7"}})
  assert.equal(range.status(),206)
  assert.equal(range.headers()["content-type"],"video/mp4")
  assert.equal((await range.body()).toString(),"ftyp")
  if (engine !== "chromium") {
    await video.evaluate(async node => { node.muted = true; await node.play() })
    await page.waitForFunction(() => document.querySelector("video").currentTime > 0)
    assert.equal(await video.evaluate(node => node.videoWidth),64)
  }
  assert.deepEqual(await (await context.request.get(url+raw)).body(),Buffer.from(clip))
  assert.ok(await paused.evaluate(node => node.isConnected))
  await page.reload()
  await audio.getByText("0:02").waitFor()
  assert.equal(Number(await audio.getAttribute("data-duration")),2)
  assert.equal(await audio.locator("audio").getAttribute("preload"),"none")
  assert.equal(await audio.locator("input").getAttribute("max"),"2")
  await play.click()
  await page.getByRole("button",{name:"Pause tone.wav"}).click()
  await play.waitFor()
  await page.locator('video[poster][src$="?playable"]').waitFor()
  await page.goto(url+(await download.getAttribute("href")).replace("/attachment",""))
  await play.waitFor()
  assert.deepEqual(errors,[])
} finally {
  await browser.close()
}

// Two seconds of unsigned 8-bit mono PCM at 8 kHz.
function wave() {
  const bytes = Buffer.alloc(44+16000,128)
  bytes.write("RIFF")
  bytes.writeUInt32LE(bytes.length-8,4)
  bytes.write("WAVEfmt ",8)
  bytes.writeUInt32LE(16,16)
  bytes.writeUInt16LE(1,20)
  bytes.writeUInt16LE(1,22)
  bytes.writeUInt32LE(8000,24)
  bytes.writeUInt32LE(8000,28)
  bytes.writeUInt16LE(1,32)
  bytes.writeUInt16LE(8,34)
  bytes.write("data",36)
  bytes.writeUInt32LE(16000,40)
  return bytes
}
