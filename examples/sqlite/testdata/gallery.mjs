import assert from "node:assert/strict"
import {createRequire} from "node:module"
import {readFileSync} from "node:fs"
import {resolve} from "node:path"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage()
  page.setDefaultTimeout(5000)
  await page.goto(process.argv[2])
  await page.addScriptTag({path: resolve(process.env.GRAIL_PLAYWRIGHT, "../trix/dist/trix.umd.js")})
  await page.waitForFunction(() => document.querySelector("trix-editor").editor)
  const source = readFileSync(0, "utf8")
  const mode = process.argv[3]
  await page.evaluate(source => document.querySelector("trix-editor").editor.loadHTML(source), source)
  const count = {edit: 3, remove: 2, revoked: 0, groups: 4, detached: 2}[mode]
  assert.equal(await page.locator("trix-editor figure").count(), count)
  await page.waitForFunction(count => {
    const images = [...document.querySelectorAll("trix-editor img")]
    return images.length === count && images.every(img => img.naturalWidth > 0)
  }, count)
  const result = await page.evaluate(mode => {
    const editor = document.querySelector("trix-editor").editor
    const doc = editor.getDocument()
    const [first, second, last, fourth] = doc.getAttachments()
    if (mode === "edit") {
      editor.composition.updateAttributesForAttachment({caption: "Tea <green> & cake"}, last)
      editor.composition.removeAttachment(first)
      const range = editor.getDocument().getRangeOfAttachment(last)
      editor.setSelectedRange(editor.getDocument().getRangeOfAttachment(second)[0])
      editor.composition.moveTextFromRange(range)
    } else if (mode === "groups") {
      editor.composition.updateAttributesForAttachment({caption: "changed"}, fourth)
    } else if (mode === "remove") {
      editor.composition.removeAttachment(second)
    }
    return document.querySelector("#body").value
  }, mode)
  process.stdout.write(result)
} finally {
  await browser.close()
}
