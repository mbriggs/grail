import assert from "node:assert/strict"
import {readFile} from "node:fs/promises"
import {browser, errors, sharedRoom} from "./browser.mjs"

try {
  const {ada, bea} = await sharedRoom()
  const tone = await readFile(new URL("./tone.mp3", import.meta.url))
  const upload = ada.locator(".compose input[type=file]")
  await upload.setInputFiles({name: "tone.mp3", mimeType: "audio/mpeg", buffer: tone})
  await ada.getByText("Send", {exact: true}).click()

  await bea.bringToFront()
  const player = bea.locator("#message-1 campfire-audio")
  const audio = player.locator("audio")
  await player.getByText("0:02").waitFor()
  assert.equal(await player.locator("audio[controls]").count(), 0)
  const download = bea.getByRole("link", {name: "Download tone.mp3"})
  assert.equal(await download.getAttribute("href"), "/rooms/1/messages/1/attachment")
  await player.getByRole("slider", {name: "Position in tone.mp3"}).fill("1")
  await player.getByText("0:01").waitFor()
  const play = player.getByRole("button", {name: "Play tone.mp3"})
  await play.click()
  await bea.waitForFunction(() => document.querySelector("audio").currentTime > 1)
  await player.getByRole("button", {name: "Pause tone.mp3"}).click()
  await play.waitFor()
  assert.equal(await audio.evaluate(node => node.paused), true)
  await bea.evaluate(() => refresh())
  assert.ok(await audio.evaluate(node => node.currentTime >= 1))
  await bea.reload()
  await player.getByText("0:02").waitFor()
  // A misleading extension must still leave a working download.
  await upload.setInputFiles({name: "text.mp3", mimeType: "audio/mpeg", buffer: Buffer.from("plain")})
  await ada.getByText("Send", {exact: true}).click()
  await bea.getByRole("link", {name: "Download text.mp3"}).waitFor()
  await bea.locator("#message-2 campfire-audio[hidden]").waitFor({state: "attached"})
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
