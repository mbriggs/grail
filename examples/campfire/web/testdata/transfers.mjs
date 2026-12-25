import assert from "node:assert/strict"
import {renewInvitation} from "./actions.mjs"
import {launch, privateClipboard} from "../../testdata/browser.mjs"

const [url,admin,member] = process.argv.slice(2)
const browser = await launch()
try {
  const context = await browser.newContext()
  await privateClipboard(context)
  await context.addCookies([{url,name:"session_token",value:admin}])
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.addInitScript(()=>Object.defineProperty(navigator,"share",{value:async data=>{
    if (window.holdShare) {
      window.shareCalls++
      await new Promise(resolve=>window.finishShare=resolve)
    }
    if (window.refuseShare) throw new DOMException("Share dismissed",window.refuseShare)
    window.shared = data
  }}))
  const check = async (kind,link) => {
    await page.getByRole("button",{name:"Copy "+kind,exact:true}).click()
    await page.getByText("Copied",{exact:true}).waitFor()
    assert.ok(await page.evaluate(()=>navigator.clipboard.readText())===link)
    const share = page.getByRole("button",{name:"Share "+kind,exact:true})
    const failure = page.getByText("Couldn't share. Try copying the link.",{exact:true})
    await page.evaluate(()=>window.refuseShare="AbortError")
    await share.click()
    assert.equal(await failure.isVisible(),false)
    const bounds = await share.boundingBox()
    await page.evaluate(()=>{
      window.refuseShare="NotAllowedError"
      window.holdShare=true
      window.shareCalls=0
    })
    await share.click()
    await page.keyboard.press("Enter")
    assert.equal(await page.evaluate(()=>window.shareCalls),1)
    await page.evaluate(()=>{ window.holdShare=false; finishShare() })
    await failure.waitFor()
    assert.deepEqual(await page.locator("[data-share]").boundingBox(),bounds)
    assert.ok(await share.evaluate(button=>button===document.activeElement))
    await page.evaluate(()=>window.refuseShare=false)
    await page.keyboard.press("Enter")
    assert.equal(await failure.isVisible(),false)
    await share.locator("img").waitFor()
    assert.ok(await page.evaluate(()=>window.shared.url)===link)
    const shared = await page.evaluate(()=>window.shared)
    assert.equal(shared.title,kind==="join link" ? "Link to join Campfire" : "Your sign-in link")
    assert.equal(shared.text.includes("private"),kind==="auto-login link")
    const qr = page.locator("[data-qr]")
    assert.ok(Buffer.from((await qr.getAttribute("href")).split("/").pop(),"base64url").toString()===link)
    await qr.click()
    await page.locator("dialog img").evaluate(image=>image.decode())
    await page.getByRole("button",{name:"Close",exact:true}).click()
    await page.locator("dialog").waitFor({state:"detached"})
  }
  await page.goto(url+"/account/edit")
  const invite = page.getByLabel("Share to invite more people")
  assert.equal(await invite.isEditable(),false)
  const original = await invite.inputValue()
  assert.ok(original.startsWith(url+"/join/"))
  const viewer = await browser.newPage()
  await viewer.context().addCookies([{url,name:"session_token",value:member}])
  await viewer.addInitScript(()=>Object.defineProperty(navigator,"canShare",{value:()=>false}))
  await viewer.goto(url+"/account/edit")
  assert.equal(await viewer.locator("#invite_url").inputValue(),original)
  assert.equal(await viewer.locator("[data-share]").isVisible(),false)
  assert.equal(await viewer.getByRole("button",{name:"Regenerate join link"}).count(),0)
  for (const [role,tab] of [["admin",page],["member",viewer]]) {
    for (const width of [390,1280]) {
      await tab.setViewportSize({width,height:844})
      const badge = tab.locator("#footer .version-badge")
      assert.equal(await badge.isVisible(),true)
      assert.equal(await badge.textContent(),"v2 & beta")
      const row = tab.getByRole("listitem").filter({has:tab.getByRole("link",{name:"Ada",exact:true})})
      await row.locator("figure img").evaluate(img=>img.decode())
      assert.ok(await tab.evaluate(()=>document.documentElement.scrollWidth <= innerWidth))
      if (process.env.ONCE_CAPTURE) await row.screenshot({path:process.env.ONCE_CAPTURE+"directory-"+role+"-"+width+".png"})
      const group = tab.locator("div").filter({has:tab.locator("#invite_url")}).last()
      if (process.env.ONCE_CAPTURE) await group.screenshot({path:process.env.ONCE_CAPTURE+"invite-"+role+"-"+width+".png"})
    }
  }
  assert.ok(await page.getByRole("button",{name:"Role: Administrator"}).isDisabled())
  assert.equal(await viewer.locator("li form").count(),0)
  // A late success from the first click must not replace the second
  // click's manual-copy instructions.
  const feedback = await viewer.locator("[data-copy]").evaluate(async button => {
    const first = Promise.withResolvers()
    Object.defineProperty(navigator,"clipboard",{value:{writeText:() => first.promise}, configurable:true})
    button.click()
    Object.defineProperty(navigator,"clipboard",{value:undefined})
    button.click()
    first.resolve()
    await first.promise
    return [button.textContent, button.classList.contains("btn--success")]
  })
  assert.deepEqual(feedback,["Copy selection",false])
  await viewer.reload()
  await viewer.evaluate(()=>Object.defineProperty(navigator,"clipboard",{value:undefined}))
  await viewer.getByRole("button",{name:"Copy join link"}).click()
  await viewer.getByText("Copy selection",{exact:true}).waitFor()
  assert.equal(await viewer.locator("#invite_url").evaluate(input=>input.value.slice(input.selectionStart,input.selectionEnd)),original)
  await page.bringToFront()
  await check("join link",original)
  const replacement = await renewInvitation(page)
  assert.notEqual(replacement,original)
  const visitor = await browser.newContext()
  assert.equal((await visitor.request.get(original)).status(),404)
  assert.equal((await visitor.request.get(replacement)).status(),200)
  await visitor.close()
  await check("join link",replacement)
  await viewer.reload()
  assert.equal(await viewer.locator("#invite_url").inputValue(),replacement)
  await viewer.getByRole("link",{name:"Ada",exact:true}).click()
  await viewer.getByAltText("Profile avatar").evaluate(image=>image.decode())
  await viewer.getByRole("button",{name:"Message Ada"}).click()
  await viewer.waitForURL("**/rooms/*")
  await viewer.locator("#composer").waitFor({state:"attached"})
  await page.getByRole("link",{name:"My settings"}).click()
  await page.waitForURL("**/users/me/profile")
  await check("auto-login link",await page.locator("#session_transfer_url").inputValue())
  for (const [tab,id] of [[viewer,2],[page,1]]) {
    const profile = "/users/"+id
    const publicProfile = await tab.goto(url+profile)
    if (tab===page) assert.equal(publicProfile.headers()["referrer-policy"],"no-referrer")
    await tab.getByRole("link",{name:"Edit my profile"}).click()
    await tab.waitForURL(url+"/users/me/profile")
    const back = tab.getByRole("link",{name:"Back",exact:true})
    assert.equal(await back.getAttribute("href"),profile)
    await back.click()
    await tab.waitForURL(url+profile)
    assert.equal(await tab.evaluate(() => document.referrer),"")
  }
  await page.goto(url+"/users/2")
  const target = await page.locator("#session_transfer_url").inputValue()
  const guest = await browser.newContext()
  const other = await guest.newPage()
  other.setDefaultTimeout(5000)
  await other.goto(target,{waitUntil:"commit"})
  await other.waitForURL(url+"/rooms/*")
  await other.goto(url+"/users/me/profile")
  assert.equal(await other.getByLabel("Email address").inputValue(),"pat@example.org")
  const returning = await browser.newPage()
  returning.setDefaultTimeout(5000)
  const destination = url+"/users/me/profile?tab=one%20two&filter=all"
  await returning.goto(destination)
  await returning.waitForURL(url+"/session/new?*")
  await returning.evaluate(() => fetch("/rooms/1").then(response => response.text()))
  await returning.goto(target,{waitUntil:"commit"})
  await returning.waitForURL(destination)
  assert.equal(await returning.getByLabel("Email address").inputValue(),"pat@example.org")
  await returning.goto(target,{waitUntil:"commit"})
  await returning.waitForURL(url+"/rooms/*")
  await page.goto(url+"/users/me/profile")
  assert.equal(await page.getByLabel("Email address").inputValue(),"ada@example.org")
} finally {
  await browser.close()
}
