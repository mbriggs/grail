import assert from "node:assert/strict"
import {launchBrowser} from "../../../internal/testcases/browser.mjs"

const old='<div class="old"><p>Dear <b>Ada</b></p></div>'
const browser=await launchBrowser()
try {
  const context=await browser.newContext({ignoreHTTPSErrors:true}), page=await context.newPage()
  page.setDefaultTimeout(10000)
  const errors=[]
  page.on("pageerror",error=>errors.push(error.message))
  page.on("console",message=>{ if (/Content.Security.Policy/i.test(message.text())) errors.push(message.text()) })
  const address=process.argv[2], editors=page.locator("lexxy-editor [contenteditable=true]")
  const sent=()=>page.evaluate(()=>new FormData(document.querySelector("form")).getAll("body"))
  const until=async(what,check)=>{
    const deadline=Date.now()+5000
    while (!await check()) { assert.ok(Date.now()<deadline,what); await page.waitForTimeout(50) }
  }
  await page.addInitScript(()=>document.addEventListener("rich-text:ready",event=>{ window.ready=Object.keys(event.detail.lexxy).includes("Lexical") && event.detail.editor===event.target.nextSibling }))
  const open=async()=>{ await page.goto(address); await page.locator("lexxy-editor:not([inert])").nth(1).waitFor() }

  // Looking changes nothing. The field is sent once, with its old HTML.
  await open()
  assert.equal(await page.locator("#body").isVisible(),false)
  assert.deepEqual(await sent(),[old])
  const first=page.getByRole("textbox",{name:"Your letter"})
  assert.equal(await first.count(),1,"the editor has the label")
  assert.equal(await first.getAttribute("aria-describedby"),"hint")
  assert.equal(await page.evaluate(()=>document.querySelector("form").checkValidity()),true,"a hidden field can't explain itself")

  assert.equal(await page.evaluate(()=>window.ready),true,"the event has the editor and its module")

  // Editing writes into the field and says so.
  await page.evaluate(()=>{ window.changes=0; document.querySelector("#body").addEventListener("input",()=>window.changes++) })
  await page.getByText("Your letter").click()
  await until("the label focuses the editor",()=>first.evaluate(editor=>editor.contains(document.activeElement)))
  await first.getByText("Dear").click()
  await page.keyboard.press("End")
  await page.keyboard.type(" and Ben")
  await until("the field follows",async()=>/Ben/.test((await sent())[0]))
  assert.match((await sent())[0],/<strong>Ada<\/strong>|<b>Ada<\/b>/)
  assert.ok(await page.evaluate(()=>window.changes)>0,"no input event")
  assert.equal(await page.locator("#plain").inputValue(),"","the other field stays as it was")

  // Half an address left in the closed link panel can't keep the form from being sent.
  const panel=page.locator("lexxy-link-dropdown").first(), link=panel.locator("input")
  await panel.locator("[name=link]").click()
  await link.fill("nowhere")
  await panel.getByRole("button",{name:"Link",exact:true}).last().click()
  assert.equal(await link.isVisible(),true,"the panel took a bad address")
  await page.keyboard.press("Escape")
  await until("the panel closes",async()=>!await link.isVisible())
  assert.equal(await page.evaluate(()=>document.querySelector("form").checkValidity()),true,"a closed panel holds up the form")

  // Turbo copies the page for its cache. The copy has the text and becomes an editor again.
  const copied=await page.evaluate(()=>{
    document.dispatchEvent(new CustomEvent("turbo:before-cache"))
    const copy=document.querySelector("form").cloneNode(true)
    const seen={editors:copy.querySelectorAll("lexxy-editor").length,hidden:copy.querySelector("#body").hidden,required:copy.querySelector("#body").required}
    document.querySelector("form").replaceWith(copy)
    return seen
  })
  assert.deepEqual(copied,{editors:0,hidden:false,required:true})
  await page.locator("lexxy-editor:not([inert])").nth(1).waitFor()
  assert.equal(await editors.count(),2)
  assert.match((await sent())[0],/Ben/)
  assert.match(await first.innerText(),/Ben/)

  // A morph with fresh HTML leaves the draft alone.
  await page.evaluate(async()=>{
    const {Turbo}=await import("application")
    const form=document.querySelector("form"), fresh=new DOMParser().parseFromString(await (await fetch(location.href)).text(),"text/html").querySelector("form")
    Turbo.morphElements(form,fresh)
  })
  assert.equal(await editors.count(),2)
  assert.equal(await page.locator("#body").isVisible(),false)
  assert.match((await sent())[0],/Ben/)

  await page.getByRole("button",{name:"Start again"}).click()
  await until("reset",async()=>(await sent())[0]===old)
  await until("the editor resets",async()=>!/Ben/.test(await first.innerText()))
  await page.waitForTimeout(200) // The editor reports a change a moment later.
  assert.deepEqual(await sent(),[old],"a reset counted as an edit")

  // What somebody types before the editor is there is text.
  let release
  const gate=new Promise(resolve=>release=resolve)
  await page.route("**/lexxy.min-*.js",async route=>{ await gate; await route.continue() })
  await page.goto(address,{waitUntil:"domcontentloaded"})
  await page.locator("#plain").fill("a < b")
  release()
  await page.locator("lexxy-editor:not([inert])").waitFor()
  assert.equal(await page.locator("#plain").inputValue(),"a < b")
  assert.equal(await editors.count(),1)

  // Without the script, the form still works.
  await page.unroute("**/lexxy.min-*.js")
  await page.route("**/lexxy.min-*.js",route=>route.abort())
  await page.goto(address,{waitUntil:"networkidle"})
  assert.equal(await page.locator("#body").isVisible(),true)
  assert.deepEqual(await sent(),[old])
  assert.deepEqual(errors,[])
} finally { await browser.close() }
