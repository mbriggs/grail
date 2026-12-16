import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage()
  for (const [index, html] of process.argv.slice(2).entries()) {
    const dom = await page.evaluate(html => {
      const root = document.createElement("div")
      root.innerHTML = html
      return {
        html: root.innerHTML,
        text: root.textContent,
        tokens: Array.from(root.querySelectorAll("[sgid]"), el => el.getAttribute("sgid"))
      }
    }, html)
    assert.equal(dom.text, "xyAda?")
    assert.deepEqual(dom.tokens, index === 0 ? [] : ["allowed"])
    assert.equal(dom.html, html)
    if (index === 1) process.stdout.write(dom.html)
  }
} finally {
  await browser.close()
}
