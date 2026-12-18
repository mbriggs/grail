import assert from "node:assert/strict"
import {base, browser, errors, sharedRoom} from "./browser.mjs"

try {
  const {ada, bea} = await sharedRoom()
  const original = bea.locator(".compose .editable")
  const editor = ada.locator(".compose .editable")
  const reply = ada.locator("#message-1").getByRole("button", {name: "Reply"})
  const literal = "<em>Kevin</em> says hi"
  // Seed the upstream mention fixture in the editor. Formatting survives
  // submission, while the mention class has no authority in stored HTML.
  await original.evaluate(node => {
    node.innerHTML = '<div><span class="mention">&lt;em&gt;Kevin&lt;/em&gt;</span> says <strong>hi</strong></div>'
  })
  await original.press("Enter")
  const card = ada.locator("#message-1")
  const options = card.locator("summary")
  const menu = card.locator(".message-actions")
  await options.waitFor()
  assert.equal(await menu.count(), 0)
  await options.click()
  await reply.waitFor()
  await options.click()
  assert.equal(await reply.isVisible(), false)
  await options.press("Enter")
  await reply.waitFor()
  assert.equal(await menu.count(), 1)
  await ada.evaluate(() => { navigator.clipboard.writeText = async url => { window.copied = url } })
  await menu.getByText("Copy link").click()
  await menu.getByText("Copied").waitFor()
  assert.equal(await ada.evaluate(() => window.copied), base + "/rooms/1/@1")
  await ada.keyboard.press("Escape")
  assert.equal(await menu.isVisible(), false)
  assert.equal(await options.evaluate(el => document.activeElement === el), true)
  await options.click()

  // A streamed message can be quoted without losing a draft by accident.
  await editor.fill("Keep me")
  ada.once("dialog", dialog => dialog.dismiss())
  await reply.click()
  assert.equal(await editor.innerText(), "Keep me")
  ada.once("dialog", dialog => dialog.accept())
  await reply.click()
  assert.equal(await editor.locator("blockquote").innerText(), literal)
  assert.equal(await editor.locator("em").count(), 0)
  assert.equal(await editor.locator("cite").innerText(), "Bea #")
  await ada.keyboard.type("Thanks!")
  assert.equal(await editor.locator(":scope > p").innerText(), "Thanks!")
  await editor.press("Enter")

  const sent = bea.locator("#message-2 .prose")
  for (const reload of [false, true]) {
    if (reload) await bea.reload()
    assert.equal(await sent.locator("blockquote").innerText(), literal)
    assert.equal(await sent.locator("em, .mention").count(), 0)
    assert.equal(await sent.locator("blockquote strong").innerText(), "hi")
    assert.equal(await sent.locator("cite").innerText(), "Bea #")
    assert.equal(await sent.locator("cite a").getAttribute("href"), base + "/rooms/1/@1")
    assert.equal(await sent.locator(":scope > p").innerText(), "Thanks!")
  }
  await sent.locator("cite a").click()
  await bea.locator("#message-1.anchor").waitFor()
  await bea.locator("#message-2 summary").click()
  await bea.locator("#message-2 .reply").click()
  assert.equal(await original.locator("blockquote blockquote").innerText(), literal)
  assert.deepEqual(await original.locator("cite").allInnerTexts(), ["Bea #", "Ada #"])

  await ada.locator(".compose input[type=file]").setInputFiles({
    name: "note.txt", mimeType: "text/plain", buffer: Buffer.from("hello")
  })
  await editor.fill("With a file")
  await editor.press("Enter")
  await ada.locator("#message-3 .attachment").waitFor()
  await ada.locator("#message-3 summary").click()
  const file = ada.locator("#message-3 .message-actions")
  await file.waitFor()
  await file.locator(".reply").waitFor()
  assert.equal(await file.getByText("Download").evaluate(a => a.href), base + "/rooms/1/messages/3/attachment")
  assert.equal(await file.getByText("Edit").evaluate(a => a.href), base + "/rooms/1/messages/3/edit")

  // Clipboard access may be denied. Offer the same link for manual copy.
  await ada.evaluate(() => { navigator.clipboard.writeText = async () => { throw new Error("denied") } })
  const prompt = ada.waitForEvent("dialog")
  const copy = file.getByText("Copy link").click()
  const dialog = await prompt
  const link = dialog.defaultValue()
  await dialog.dismiss()
  await copy
  assert.equal(link, base + "/rooms/1/@3")
  await options.click()
  await reply.waitFor()
  assert.equal(await file.isVisible(), false)

  await ada.locator("#message-3 summary").click()
  await file.locator(".reply").click()
  const slot = editor.locator("blockquote action-text-attachment")
  assert.equal(await slot.innerText(), "[note.txt]")
  assert.equal(await slot.evaluate(node => node.isContentEditable), false)
  await ada.keyboard.type("Received")
  await editor.press("Enter")
  const quote = bea.locator("#message-4 blockquote")
  assert.equal(await quote.innerText(), "With a file [note.txt]")
  assert.equal(await quote.locator("[sgid]").count(), 0)

  for (const path of ["/searches?q=Kevin", "/rooms/1/messages/1"]) {
    await ada.goto(base + path)
    await card.waitFor()
    assert.equal(await options.isVisible(), false)
    assert.equal(await menu.count(), 0)
  }
  const plain = await browser.newContext({javaScriptEnabled: false, storageState: await ada.context().storageState()})
  const page = await plain.newPage()
  await page.goto(base + "/rooms/1")
  assert.equal(await page.locator("#message-3 summary").isVisible(), false)
  assert.equal(await page.locator("#message-3").getByText("Edit", {exact: true}).isVisible(), true)
  await plain.close()
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
