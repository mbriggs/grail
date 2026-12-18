import assert from "node:assert/strict"
import {createRequire} from "node:module"
import {transferFiles} from "./actions.mjs"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url,token] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage({viewport:{width:390,height:844}})
  await page.context().addCookies([{url,name:"session_token",value:token}])
  await page.goto(url+"/rooms/1")
  await page.locator("#composer [contenteditable=true]").waitFor()
  const picked = page.locator("#picked-files")
  const stem = "Quarterly report for international accounts.final"
  const names = [stem+".pdf",stem+".csv","README",".env"]
  await page.locator("#files").setInputFiles(names.map(name => ({name,mimeType:"text/plain",buffer:Buffer.from("draft")})))
  for (const name of names) {
    const remove = picked.getByRole("button",{name:"Remove "+name,exact:true})
    await remove.scrollIntoViewIfNeeded()
    assert.equal(await remove.getAttribute("title"),name)
    const label = remove.locator("bdi")
    assert.equal(await label.textContent(),name)
    if (name.startsWith(stem)) {
      assert.ok(await label.evaluate(node => {
        const [base, ext] = node.children
        return base.scrollWidth > base.clientWidth && ext.scrollWidth === ext.clientWidth &&
          ext.getBoundingClientRect().right <= node.getBoundingClientRect().right + 1
      }),name)
      assert.equal(await label.locator("span:last-child").textContent(),name.slice(-4))
    }
    await remove.click()
  }
  assert.equal(await picked.getByRole("button").count(),0)
  const editor = page.locator("#composer [contenteditable=true]")
  await editor.pressSequentially("Unsent")
  // Even outside the drop targets the browser must not open a file over the draft.
  assert.ok(await transferFiles(page.locator(".search-link"), "drop", "outside.txt"))
  assert.ok(await transferFiles(page.locator("[data-stream]"), "drop", "history<b>.txt"))
  assert.ok(await transferFiles(page.locator("#attach"), "paste", "paste.txt"))
  assert.deepEqual(await picked.locator("bdi").allTextContents(), ["history<b>.txt","paste.txt"])
  assert.equal(await editor.innerText(),"Unsent")
} finally {
  await browser.close()
}
