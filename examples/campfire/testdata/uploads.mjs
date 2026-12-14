import assert from "node:assert/strict"
import {base, browser, errors, sharedRoom} from "./browser.mjs"

try {
  const {ada, bea} = await sharedRoom()
  const upload = ada.locator(".compose input[type=file]")
  const editor = ada.locator(".compose .editable")
  const send = ada.getByText("Send", {exact: true})
  const failed = ada.locator("#outbox article:has([role=alert])")
  const file = name => ({name, buffer: Buffer.from(name), mimeType: "text/plain"})
  const messages = "**/rooms/1/messages"
  const requests = []
  ada.on("request", req => {
    if (req.method() === "POST" && req.url() === base + "/rooms/1/messages") requests.push(req)
  })

  await upload.setInputFiles([file("z.txt"), file("a.txt")])
  await ada.locator("#timeline").evaluate(node => {
    const dataTransfer = new DataTransfer()
    dataTransfer.items.add(new File(["drop"], "<b>drop.txt"))
    dataTransfer.items.add(new File(["drop"], "c.txt"))
    node.dispatchEvent(new DragEvent("drop", {dataTransfer, bubbles: true, cancelable: true}))
  })
  const list = ada.locator(".attachments")
  assert.equal(await list.locator("b").count(), 0)
  await list.getByText(/drop/).click()
  assert.deepEqual(await list.locator("button").allTextContents(), ["Remove a.txt", "Remove c.txt", "Remove z.txt"])
  await editor.fill("Together")
  await ada.route(messages, route => route.fulfill({status: 404}), {times: 1})
  await send.click()
  await failed.getByRole("alert").waitFor()
  assert.equal(await failed.locator("small").textContent(), "a.txt")
  await bea.locator("#message-3 .prose").waitFor()
  const cards = bea.locator("#timeline article")
  assert.equal(await cards.count(), 3)
  assert.equal(new Set(await cards.evaluateAll(rows => rows.map(row => row.dataset.clientMessageId))).size, 3)
  assert.deepEqual(await cards.locator(".prose").allInnerTexts(), ["Together"])
  for (const [index, contents] of ["drop", "z.txt"].entries()) {
    const path = await cards.nth(index).locator(".attachment").getAttribute("href")
    assert.equal(await (await bea.request.get(base + path)).text(), contents)
  }
  assert.equal(requests.length, 4)
  await failed.getByText("Restore").click()
  assert.equal(await editor.innerText(), "")
  assert.deepEqual(await list.locator("button").allTextContents(), ["Remove a.txt"])
  await send.click()
  await bea.locator("#message-4 .attachment").waitFor()

  await upload.setInputFiles([{...file("big.txt"), buffer: Buffer.alloc(5 * 1024 * 1024 + 1)}, file("small.txt")])
  await send.click()
  await failed.getByText(/larger than 5 MiB/).waitFor()
  await bea.locator("#message-5 .attachment").waitFor()
  assert.equal(requests.length, 6)
  assert.equal(await failed.locator("small").textContent(), "big.txt")
  await failed.getByText("Dismiss").click()

  // Capacity is checked before any part of a draft leaves the composer.
  await upload.setInputFiles(Array.from({length: 8}, (_, i) => file(i + ".txt")))
  await editor.fill("Stay here")
  await send.click()
  assert.equal(await editor.innerText(), "Stay here")
  assert.equal(await list.locator("button").count(), 8)
  assert.equal(requests.length, 6)
  await upload.setInputFiles([])
  await editor.fill("")
  for (const error of ["offline", "redirect"]) {
    await upload.setInputFiles(file(error + ".txt"))
    await ada.route(messages, route => error === "offline" ? route.abort() :
      route.fulfill({status: 302, headers: {location: "/session/new"}}), {times: 1})
    await send.click()
    await failed.getByRole("alert").waitFor()
    assert.equal(await failed.locator("small").textContent(), error + ".txt")
    await failed.getByText("Dismiss").click()
  }
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
