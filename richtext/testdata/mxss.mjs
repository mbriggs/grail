import assert from "node:assert/strict"
import {launchBrowser} from "../../internal/testcases/browser.mjs"

const chunks = []
for await (const chunk of process.stdin) chunks.push(chunk)
const cases = JSON.parse(Buffer.concat(chunks).toString("utf8"))
assert.ok(Array.isArray(cases) && cases.length > 0, "empty mXSS corpus")

const forbiddenTags = new Set(["SCRIPT", "SVG", "MATH", "IFRAME", "STYLE", "OBJECT", "EMBED", "TEMPLATE", "NOSCRIPT"])

const browser = await launchBrowser()
try {
  const page = await browser.newPage()
  for (const item of cases) {
    const result = await page.evaluate(async html => {
      window.__mxss = 0
      const root = document.createElement("div")
      document.body.replaceChildren(root)
      root.innerHTML = html
      const first = root.innerHTML
      // Double-parse to surface DOMPurify/OWASP-style mXSS mutations.
      root.innerHTML = first
      await new Promise(resolve => setTimeout(resolve, 10))
      const tags = []
      const badAttrs = []
      for (const el of root.querySelectorAll("*")) {
        tags.push(el.tagName)
        for (const attr of el.attributes) {
          const name = attr.name.toLowerCase()
          if (name.startsWith("on") || name === "style" || name === "srcdoc") {
            badAttrs.push(`${el.tagName}:${attr.name}=${attr.value}`)
          }
          if (name === "href" && !/^https?:\/\//i.test(attr.value)) {
            badAttrs.push(`${el.tagName}:href=${attr.value}`)
          }
        }
      }
      return {fired: window.__mxss, first, second: root.innerHTML, tags, badAttrs}
    }, item.html)
    assert.equal(result.fired, 0, `${item.name}: script executed`)
    assert.deepEqual(result.badAttrs, [], `${item.name}: unsafe attributes`)
    for (const tag of result.tags) {
      assert.ok(!forbiddenTags.has(tag), `${item.name}: forbidden tag ${tag}`)
    }
    assert.equal(result.second, result.first, `${item.name}: DOM mutated on re-parse`)
  }
} finally {
  await browser.close()
}
