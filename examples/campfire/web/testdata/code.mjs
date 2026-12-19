import {messageAction, post, readers} from "./actions.mjs"
import {cableConnection} from "./connection.mjs"
import {launchMedia} from "../../testdata/browser.mjs"
import assert from "node:assert/strict"

const browser = await launchMedia()
try {
  const [url,ada,member] = process.argv.slice(2)
  const {page,other} = await readers(browser,url,ada,member)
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
  await messageAction(other.locator("article").first(), "Reply")
  await other.locator("#composer blockquote").filter({hasText:"package main"}).waitFor()
  const draft = await other.locator("#composer").evaluate(el => el.value)
  assert.ok(draft.includes("package main<br>func hello() {}"))
  assert.ok(!draft.includes("hljs"))
  await other.goto(url+"/rooms/2")
  await other.locator("#composer [contenteditable=true]").waitFor()
  assert.equal(await other.locator("#composer blockquote").count(),0)
  await other.goto(url+"/rooms/1")
  await other.locator("#composer blockquote").filter({hasText:"package main"}).waitFor()
  await other.getByRole("button",{name:"Send",exact:true}).click()
  const quote = other.locator("article message-content blockquote")
  assert.equal(await quote.locator("pre.language-go").textContent(),"package main\nfunc hello() {}")
  assert.equal(await quote.locator("pre").last().textContent(),"one\ntwo")
  assert.equal(await other.locator("message-content cite a").getAttribute("href"),url+"/rooms/1/@1")
  await post(page, '<pre data-language="unknown">def greet(name)\n  puts "Hi"\nend</pre>')
  await other.locator("pre.hljs").filter({hasText:"def greet"}).waitFor()
} finally {
  await browser.close()
}
