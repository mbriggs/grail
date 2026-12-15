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
  await editor.evaluate(field => {
    const range = document.createRange()
    const text = field.querySelector("p").firstChild
    range.setStart(text, 0)
    range.setEnd(text, 5)
    getSelection().removeAllRanges()
    getSelection().addRange(range)
  })
  await page.keyboard.insertText("Edited")
  const body = await editor.evaluate(field => {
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
  process.stdout.write(body)
} finally {
  await browser.close()
}
