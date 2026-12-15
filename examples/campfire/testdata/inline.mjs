import assert from "node:assert/strict"
import {readFileSync} from "node:fs"
import {browser} from "./browser.mjs"

try {
  const page = await browser.newPage()
  page.setDefaultTimeout(5000)
  await page.setContent(readFileSync(0, "utf8"))
  await page.addScriptTag({path: "assets/editor.js"})
  const editor = page.locator(".editable")
  await editor.focus()
  assert.deepEqual(await editor.locator("action-text-attachment").allTextContents(),
    ["@Ada <&>", ":wave:", "@Ada <&>"])
  // Delete one repeated mention as a unit. The first mention must keep
  // its identity, and undo must restore the second in its original place.
  const slots = editor.locator("action-text-attachment")
  const tokens = () => slots.evaluateAll(nodes => nodes.map(node => node.getAttribute("sgid")))
  const original = await tokens()
  await slots.last().evaluate(node => {
    const range = document.createRange()
    range.setStartAfter(node)
    range.collapse(true)
    getSelection().removeAllRanges()
    getSelection().addRange(range)
  })
  await page.keyboard.press("Backspace")
  assert.equal(await slots.count(), 2)
  assert.deepEqual(await tokens(), original.slice(0, 2))
  await page.keyboard.press("ControlOrMeta+z")
  assert.deepEqual(await tokens(), original)
  await editor.evaluate(field => {
    const range = document.createRange()
    const text = field.querySelector("p").firstChild
    range.setStart(text, 0)
    range.setEnd(text, 5)
    getSelection().removeAllRanges()
    getSelection().addRange(range)
  })
  await page.keyboard.insertText("Edited")
  const submit = () => editor.evaluate(field => {
    const form = field.closest("form")
    let submitted
    form.addEventListener("submit", event => {
      if (!event.defaultPrevented) submitted = new FormData(form)
      event.preventDefault()
    }, {once: true})
    form.requestSubmit()
    if (submitted?.get("message[format]") !== "html") throw new Error("missing rich submission")
    return submitted.get("message[body]")
  })
  const body = await submit()
  assert.doesNotMatch(body, /contenteditable/i)
  const bare = await slots.first().evaluate(node => {
    node.closest(".editable").replaceChildren(node)
    return node.outerHTML
  })
  assert.equal(await submit(), bare.replace(' contenteditable="false"', ""))
  assert.equal(await slots.first().evaluate(node => node.isContentEditable), false)
  process.stdout.write(body)
} finally {
  await browser.close()
}
