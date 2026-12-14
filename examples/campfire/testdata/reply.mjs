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
  await reply.waitFor()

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
  await bea.locator("#message-2 .reply").click()
  assert.equal(await original.locator("blockquote blockquote").innerText(), literal)
  assert.deepEqual(await original.locator("cite").allInnerTexts(), ["Bea #", "Ada #"])

  await ada.locator(".compose input[type=file]").setInputFiles({
    name: "note.txt", mimeType: "text/plain", buffer: Buffer.from("hello")
  })
  await editor.fill("With a file")
  await editor.press("Enter")
  await ada.locator("#message-3 .attachment").waitFor()
  assert.equal(await ada.locator("#message-3 .reply").count(), 0)
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
