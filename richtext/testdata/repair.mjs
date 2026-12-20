import assert from "node:assert/strict"
import {launchBrowser} from "../../internal/testcases/browser.mjs"

const browser = await launchBrowser()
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
