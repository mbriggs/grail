import assert from "node:assert/strict"
import {browser, errors, sharedRoom} from "./browser.mjs"

// Use the same dual-format clipboard as Campfire's RichTextEditorHelper.
async function paste(editor, text, html, files = []) {
  await editor.focus()
  await editor.evaluate((field, {text, html, files}) => {
    const clipboardData = new DataTransfer()
    clipboardData.setData("text/plain", text)
    if (html) clipboardData.setData("text/html", html)
    for (const name of files) clipboardData.items.add(new File(["pasted"], name))
    field.dispatchEvent(new ClipboardEvent("paste", {clipboardData, bubbles: true, cancelable: true}))
  }, {text, html, files})
}

try {
  const {ada, bea} = await sharedRoom()
  const editor = ada.locator(".editable")
  const first = bea.locator("#message-1 .prose")
  const cells = ["Name", "Points", "Jason", "10"]
  const table = "<table><tr><th>Name</th><th>Points</th></tr><tr><td>Jason</td><td>10</td></tr></table>"
  await paste(editor, "Name Points\nJason 10", table)
  assert.deepEqual(await editor.locator("th,td").allTextContents(), cells)
  await editor.press("Enter")
  await first.locator("td").first().waitFor()
  assert.deepEqual(await first.locator("th,td").allTextContents(), cells)

  // Edit the persisted table and round-trip the same formatted blocks as
  // the upstream Trix edit case through an ordinary HTML form submission.
  await ada.locator("#message-1 summary").click()
  await ada.locator("#message-1").getByText("Edit").click()
  await ada.waitForURL("**/rooms/1/messages/1/edit")
  assert.deepEqual(await editor.locator("th,td").allTextContents(), cells)
  await editor.press("ControlOrMeta+End")
  const rich = '<div>Hello <strong>bold</strong> <em>italic</em> <del>gone</del> <a href="https://example.com/">link</a><br>second line</div><h1>Heading</h1><blockquote>quoted</blockquote><pre>\n\nline 1\nline 2</pre><ul><li>one</li><li>two</li></ul><ol><li>first</li></ol>'
  await paste(editor, "Hello", rich)
  await ada.getByText("Save changes", {exact: true}).click()
  await first.locator("h1").waitFor()
  await bea.reload()
  assert.deepEqual(await first.locator("th,td").allTextContents(), cells)
  for (const [selector, text] of Object.entries({
    "strong,b": "bold", "em,i": "italic", "del,s,strike": "gone",
    "a": "link", "h1": "Heading", "blockquote": "quoted",
    "pre": "\nline 1\nline 2", "ul li:last-child": "two", "ol li": "first"
  })) assert.equal(await first.locator(selector).innerText(), text)
  assert.equal(await first.locator("a").getAttribute("href"), "https://example.com/")

  const saved = await first.innerHTML()
  // Saving the stored formatting a second time must not flatten it.
  await ada.waitForURL("**/rooms/1/messages/1")
  await ada.getByText("Edit", {exact: true}).click()
  await editor.locator("blockquote").waitFor()
  await ada.getByText("Save changes", {exact: true}).click()
  await ada.waitForURL("**/rooms/1/messages/1")
  assert.equal(await ada.locator("#message-1 .prose").innerHTML(), saved)

  const draft = bea.locator(".editable")
  const requests = []
  await bea.route("**/clipboard-probe", route => {
    requests.push(route.request().url())
    return route.abort()
  })
  await paste(draft, "fallback", `<section><b id="copied" style="background:url(/clipboard-probe)">Keep</b><img src="/clipboard-probe"><a href="javascript:void(0)">label</a><script>ignored</script><svg><text>ignored</text></svg></section>`)
  assert.equal(await draft.innerText(), "Keeplabel")
  assert.equal(await draft.locator("img,svg,script,[id],[style],a[href]").count(), 0)
  for (const html of [null, "<b>界</b>".repeat(3500), "<i>".repeat(110) + "deep"]) {
    await draft.fill("")
    await paste(draft, "<strong>literal</strong>", html)
    assert.equal(await draft.innerText(), "<strong>literal</strong>")
    assert.equal(await draft.locator("strong,i").count(), 0)
  }
  await draft.fill("Left Right")
  await draft.press("Home")
  for (let i = 0; i < 5; i++) await draft.press("ArrowRight")
  await paste(draft, "middle", "<b>middle </b>")
  assert.equal(await draft.innerText(), "Left middle Right")
  await draft.press("ControlOrMeta+z")
  assert.equal(await draft.innerText(), "Left Right")
  const attachment = bea.locator(".compose input[type=file]")
  await paste(draft, "ignored", null, ["one.txt", "two.txt"])
  await paste(draft, "ignored", null, ["note.txt"])
  assert.deepEqual(await attachment.evaluate(input => Array.from(input.files, f => f.name)), ["note.txt", "one.txt", "two.txt"])
  await bea.getByText("Remove one.txt").click()
  await bea.getByText("Remove two.txt").click()
  assert.equal(await attachment.evaluate(input => input.files[0].name), "note.txt")
  assert.equal(await draft.innerText(), "Left Right")
  await draft.press("Enter")
  await bea.locator("#message-2 .attachment").waitFor()
  assert.match(await bea.locator("#message-2 .attachment").innerText(), /note\.txt/)
  assert.deepEqual(requests, [])
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
