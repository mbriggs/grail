import {post, readers} from "./actions.mjs"
import {cableConnection} from "./connection.mjs"
import {launch} from "./media-browser.mjs"
import assert from "node:assert/strict"

const browser = await launch()
try {
  const {page,other} = await readers(browser,...process.argv.slice(2))
  assert.equal(await other.evaluate(() => performance.getEntriesByName(new URL("/assets/highlight.min.js",location).href).length),0)
  const blocked = page.waitForEvent("requestfailed", request => request.url().endsWith("/highlight.min.js"))
  await page.route("**/highlight.min.js", route => route.abort())
  const source = '<pre data-language="go">package main<br>func hello() {}</pre><pre>one<br><strong>two</strong></pre>'
  await post(page, source)
  await blocked
  const plain = page.locator("message-content pre").first()
  assert.equal(await plain.textContent(),"package main\nfunc hello() {}")
  assert.equal(await plain.locator("span").count(),0)
  const code = other.locator("message-content pre").first()
  async function check() {
    await other.locator("pre.language-go .hljs-keyword").first().waitFor()
    assert.equal(await code.textContent(),"package main\nfunc hello() {}")
    assert.equal(await code.locator(".hljs-keyword").first().textContent(),"package")
    assert.equal(await other.locator("message-content pre strong").textContent(),"two")
    assert.equal(await other.locator("message-content pre br").count(),0)
  }
  await check()
  const original = await code.elementHandle()
  await cableConnection(other,"disconnect")
  await cableConnection(other,"connect")
  assert.ok(await original.evaluate(node => node.isConnected))
  await other.reload()
  await check()
  await post(page, '<pre data-language="unknown">def greet(name)\n  puts "Hi"\nend</pre>')
  await other.locator("pre.hljs").filter({hasText:"def greet"}).waitFor()
} finally {
  await browser.close()
}
