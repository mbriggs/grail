import assert from "node:assert/strict"
import {browser, errors, sharedRoom} from "./browser.mjs"

try {
  const {ada, bea} = await sharedRoom()
  const image = await ada.evaluate(() => {
    const canvas = document.createElement("canvas")
    canvas.width = canvas.height = 64
    return canvas.toDataURL().split(",")[1]
  })
  const buffer = Buffer.from(image, "base64")
  for (const name of ["moon.png", "stars.png", "archive.zip", "wrong.jpg"]) {
    await ada.locator(".compose input[type=file]").setInputFiles({
      name, mimeType: "application/octet-stream", buffer: name.endsWith(".zip") ? Buffer.from("zip") : buffer
    })
    await ada.getByText("Send", {exact: true}).click()
    await bea.getByRole("link", {name: "Download " + name}).waitFor()
  }
  await bea.bringToFront()
  await bea.evaluate(() => {
    window.calls = []
    navigator.canShare = () => true
    navigator.share = async ({files: [file]}) => {
      const bytes = new Uint8Array(await file.arrayBuffer())
      window.calls.push([file.name, file.type, btoa(String.fromCharCode(...bytes))])
      if (window.refuse) throw new DOMException("", window.refuse)
      if (window.hold) await new Promise(resolve => window.finish = resolve)
    }
  })
  const viewer = bea.getByRole("dialog")
  const open = async name => {
    await bea.getByRole("img", {name, exact: true}).click()
    await viewer.waitFor()
  }
  const close = async () => {
    await bea.keyboard.press("Escape")
    await viewer.waitFor({state: "hidden"})
  }
  const share = viewer.getByRole("button", {name: "Share", exact: true})
  const retry = viewer.getByText("Ready, tap to share")
  const failed = viewer.getByText("Couldn't share this file")
  const calls = () => bea.evaluate(() => window.calls)
  assert.equal(await bea.locator("#message-3 campfire-picture").count(), 0)

  await open("moon.png")
  await bea.evaluate(() => refresh())
  assert.equal(await viewer.isVisible(), true)
  await bea.evaluate(() => window.hold = true)
  await share.click()
  await bea.waitForFunction(() => window.finish !== undefined)
  await viewer.getByText("Sharing…").evaluate(button => button.click())
  await bea.evaluate(() => { window.hold = false; window.finish() })
  await share.waitFor()
  assert.deepEqual(await calls(), [["moon.png", "image/png", image]])

  await bea.evaluate(() => window.refuse = "NotAllowedError")
  await share.click()
  await retry.waitFor()
  // A second gesture must use the already downloaded File.
  const pattern = "**/attachment?revision=*"
  await bea.route(pattern, route => route.abort())
  await bea.evaluate(() => window.refuse = null)
  await retry.click()
  await share.waitFor()
  assert.equal((await calls()).length, 3)
  await share.click()
  await failed.waitFor()
  assert.equal((await calls()).length, 3)
  await bea.unroute(pattern)
  await bea.evaluate(() => window.refuse = "NotAllowedError")
  await failed.click()
  await retry.waitFor()
  await close()

  await bea.evaluate(() => window.refuse = null)
  await open("stars.png")
  await share.click()
  await share.waitFor()
  assert.deepEqual((await calls()).at(-1), ["stars.png", "image/png", image])
  await close()
  await open("wrong.jpg")
  await share.click()
  await failed.waitFor()
  assert.equal((await calls()).length, 5)
  await close()
  // A live replacement removes the card while the original is in flight.
  await open("moon.png")
  const pending = Promise.withResolvers()
  await bea.route(pattern, route => pending.resolve(route), {times: 1})
  const aborted = bea.waitForEvent("requestfailed", req => req.url().includes("/attachment?revision="))
  await share.click()
  const route = await pending.promise
  await bea.locator("#message-1").evaluate(card => card.replaceWith(card.cloneNode(true)))
  await viewer.waitFor({state: "hidden"})
  await aborted
  await route.continue()
  assert.equal((await calls()).length, 5)
  await bea.evaluate(() => navigator.canShare = () => false)
  await open("moon.png")
  assert.equal(await share.count(), 0)
  await viewer.getByRole("link", {name: "Download"}).waitFor()
  await close()
  await bea.locator("#message-2 summary").click()
  await bea.locator("#message-2 .reply").click()
  const editor = bea.locator(".compose .editable")
  assert.equal(await editor.locator("action-text-attachment").innerText(), "[stars.png]")
  await editor.press("Enter")
  for (const reload of [false, true]) {
    if (reload) await ada.reload()
    const preview = ada.locator('#message-5 blockquote img[alt="[stars.png]"]')
    await preview.scrollIntoViewIfNeeded()
    await preview.evaluate(img => img.decode())
    assert.equal(await preview.evaluate(img => img.naturalWidth), 64)
    assert.match(await preview.getAttribute("src"), /^\/rooms\/1\/messages\/2\/preview\?file=[0-9a-f-]{36}$/)
  }
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
