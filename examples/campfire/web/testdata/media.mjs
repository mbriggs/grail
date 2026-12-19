import {cableConnection} from "./connection.mjs"
import assert from "node:assert/strict"
import {execFileSync} from "node:child_process"
import {mediaEngine as engine, launchMedia} from "../../testdata/browser.mjs"

const [url, token, worker] = process.argv.slice(2)
const browser = await launchMedia()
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
  const video = page.locator("message-file video")
  await page.getByRole("link",{name:"Download fake.mp4"}).waitFor()
  const {audio,play,download,paused} = await checkAudio(page, "tone.wav", wave())
  await cableConnection(page,"disconnect")
  await cableConnection(page,"connect")
  assert.ok(await paused.evaluate(node=>node.isConnected && node.currentTime===1))
  await play.click()
  await page.getByRole("button",{name:"Pause tone.wav"}).click()
  await play.waitFor()
  assert.equal(await video.count(),1)
  assert.equal(await video.getAttribute("preload"),"none")
  assert.equal(await video.getAttribute("poster"),null)
  await video.evaluate(async node => { node.muted = true; await node.play(); node.pause() })
  assert.equal(await video.evaluate(node => node.videoWidth),64)
  const raw = await video.getAttribute("src")
  const source = await context.request.get(url+raw)
  assert.deepEqual(await source.body(),Buffer.from(clip))
  const preview = new URL(raw, url)
  preview.searchParams.set("preview","")
  assert.equal((await context.request.get(preview.href)).status(),404)
  const pendingPoster = Promise.withResolvers()
  await page.route("**/attachment?*&preview", async route => {
    await pendingPoster.promise
    await route.continue()
  }, { times: 1 })
  for (const kind of ["audio","video"]) assert.equal((await page.request.get(worker)).status(),200,kind)
  await page.locator('video[poster][src$="&playable"]').waitFor()
  assert.deepEqual(await video.evaluate(node => [node.getAttribute("width"),node.getAttribute("height")]),["64","64"])
  const size = await video.evaluate(node => [node.offsetWidth,node.offsetHeight])
  pendingPoster.resolve()
  assert.deepEqual(size,[32,32])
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
  // The worker replaced only the presentation. A later reconnect
  // with the same playable copy must leave its player mounted.
  const playable = await video.elementHandle()
  await cableConnection(page,"disconnect")
  await cableConnection(page,"connect")
  assert.ok(await playable.evaluate(node => node.isConnected))
  await page.reload()
  await audio.getByText("0:02").waitFor()
  assert.equal(Number(await audio.getAttribute("data-duration")),2)
  assert.equal(await audio.locator("audio").getAttribute("preload"),"none")
  assert.equal(await audio.locator("input").getAttribute("max"),"2")
  await play.click()
  await page.getByRole("button",{name:"Pause tone.wav"}).click()
  await play.waitFor()
  await page.locator('video[poster][src$="&playable"]').waitFor()
  await checkMP3(page)
  await checkTIFF(page)
  await page.goto(url+(await download.getAttribute("href")).split("/attachment")[0])
  await play.waitFor()
  assert.deepEqual(errors,[])
} finally {
  await browser.close()
}

async function checkTIFF(page) {
  const buffer = execFileSync("ffmpeg", ["-v","error","-f","lavfi","-i",
    "color=red:s=128x64","-frames:v","1","-c:v","tiff","-f","image2pipe","pipe:1"])
  await page.locator("#files").setInputFiles({name:"scan.bin",mimeType:"application/octet-stream",buffer})
  await page.getByRole("button",{name:"Send",exact:true}).click()
  const link = page.locator('message-file a[download="scan.bin"]')
  await page.getByRole("link",{name:"Download scan.bin"}).waitFor()
  assert.equal((await page.request.get(worker)).status(),200)
  const image = link.locator("img")
  await image.waitFor()
  await page.reload()
  assert.deepEqual(await image.evaluate(async img => {
    await img.decode()
    return [img.naturalWidth,img.naturalHeight]
  }),[128,64])
  const original = await link.getAttribute("href")
  assert.deepEqual(await (await page.request.get(url+original)).body(),buffer)
  await page.goto(url+"/searches?q=scan")
  await link.click()
  const viewer = page.getByRole("dialog",{name:/Image Viewer/})
  await page.waitForFunction(() => document.querySelector("dialog.lightbox img")?.naturalWidth > 0)
  assert.deepEqual(await viewer.locator("img").evaluate(async img => {
    await img.decode()
    return [img.naturalWidth,img.naturalHeight]
  }),[128,64])
  assert.equal(await viewer.getByRole("link",{name:"Download file"}).getAttribute("href"),url+original)
  await page.keyboard.press("Escape")
  await viewer.waitFor({state:"detached"})
  await page.goto(url+"/rooms/1")
}

async function checkMP3(page) {
  // Match Once's two-second mono MP3 without depending on its checkout.
  const tone = execFileSync("ffmpeg", ["-v","error","-f","lavfi","-i",
    "sine=frequency=440:sample_rate=22050:duration=2","-c:a","libmp3lame","-b:a","32k","-f","mp3","pipe:1"])
  await page.locator("#files").setInputFiles({name:"tone.mp3", mimeType:"audio/mpeg", buffer:tone})
  await page.getByRole("button",{name:"Send",exact:true}).click()
  const {audio,play,paused} = await checkAudio(page, "tone.mp3", tone)
  await play.click()
  await page.waitForFunction(node => node.currentTime > 1, paused)
  await audio.getByRole("button",{name:"Pause tone.mp3"}).click()
  await play.waitFor()
  const slider = audio.getByRole("slider",{name:"Position in tone.mp3"})
  await slider.press("Home")
  assert.equal(await paused.evaluate(node => node.paused && node.currentTime === 0),true)
  assert.equal(await slider.evaluate(node => node.ariaValueText),"0:00")
  assert.equal(await audio.locator("span").innerText(),"0:00")
  assert.equal((await page.request.get(worker)).status(),200)
  await page.reload()
  await audio.getByText("0:02").waitFor()
  assert.equal(Math.floor(Number(await audio.getAttribute("data-duration"))),2)
}

async function checkAudio(page, name, bytes) {
  const audio = page.locator(`campfire-audio[data-name="${name}"]`)
  await audio.scrollIntoViewIfNeeded()
  await audio.getByText("0:02").waitFor()
  assert.equal(await audio.locator("audio[controls]").count(),0)
  const download = page.getByRole("link",{name:"Download "+name})
  assert.equal(await download.getAttribute("download"),name)
  const original = await page.request.get(url+await download.getAttribute("href"))
  assert.equal(original.headers()["content-type"],"application/octet-stream")
  assert.deepEqual(await original.body(),bytes)
  const slider = audio.getByRole("slider",{name:"Position in "+name})
  await slider.press("Home")
  await slider.evaluate(input => {
    input.value = 1
    input.dispatchEvent(new Event("input"))
  })
  await audio.getByText("0:01").waitFor()
  const paused = await audio.locator("audio").elementHandle()
  assert.equal(await paused.evaluate(node => node.currentTime),1)
  return {audio,play:audio.getByRole("button",{name:"Play "+name}),download,paused}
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
