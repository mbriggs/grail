import assert from "node:assert/strict"
import {launchBrowser} from "../../../internal/testcases/browser.mjs"

const browser=await launchBrowser()
try {
  const page=await (await browser.newContext({ignoreHTTPSErrors:true})).newPage()
  page.setDefaultTimeout(10000)
  const scripts=[], refused=[]
  page.on("request",request=>{ if (request.url().includes("lexxy.min")) scripts.push(new URL(request.url()).pathname) })
  page.on("console",message=>{ if (/Content.Security.Policy/i.test(message.text())) refused.push(message.text()) })
  page.on("pageerror",error=>refused.push(error.message))
  await page.goto(process.argv[2],{waitUntil:"networkidle"})
  assert.deepEqual(scripts,[],"loaded before the page asked")

  await page.evaluate(()=>import("/assets/lexxy.min.js").then(()=>{}))
  const field=page.locator("lexxy-editor [contenteditable=true]")
  await field.waitFor()
  assert.equal(scripts.length,1)
  assert.match(scripts[0],/lexxy\.min-[0-9a-f]{24}\.js$/)

  assert.equal(await field.locator("b").innerText(),"Photo 12")
  await field.getByText("One").click()
  await page.keyboard.type(" typed ")
  // What the form would send. The caret can be anywhere in the word.
  const sent=()=>page.evaluate(()=>new FormData(document.querySelector("form")).get("body"))
  const deadline=Date.now()+5000
  let body=await sent()
  while (!body.includes(" typed ") && Date.now()<deadline) {
    await page.waitForTimeout(50)
    body=await sent()
  }
  assert.match(body,/ typed /)
  assert.match(body,/<action-text-attachment[^>]* sgid="12"/)
  assert.deepEqual(refused,[])
} finally { await browser.close() }
