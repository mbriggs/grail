import {deleteFrom, nextPost} from "./actions.mjs"
import assert from "node:assert/strict"
import {launch, request as api} from "../../testdata/browser.mjs"

const [url,token,privateRoom] = process.argv.slice(2)
const browser = await launch()
try {
  const context = await browser.newContext()
  await context.addCookies([{url,name:"session_token",value:token}])
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  const errors = []
  page.on("pageerror", error => errors.push(error))
  let fault
  await page.route("**/rooms/1/messages", async route => {
    if (route.request().method() !== "POST") return route.continue()
    if (fault) return fault(route)
    return route.continue()
  })
  await page.goto(url+"/rooms/1")
  const input = page.locator("#files")
  const editor = page.locator("#composer [contenteditable=true]")
  const send = page.getByRole("button",{name:"Send",exact:true})
  const status = page.locator("main form > [role=status]")
  await editor.waitFor()
  const icon = await (await context.request.get(url+"/assets/campfire-icon.png")).body()
  const file = name => ({name,mimeType:"image/png",buffer:icon})
  // Replay an actual prior post as a stale upload acknowledgement.
  await input.setInputFiles(file("picture.png"))
  await send.click()
  const picture = page.locator('article a.message-file[download="picture.png"]')
  await picture.waitFor()
  // A second submission cannot resolve an earlier uncertain delivery.
  fault = route => route.abort()
  await input.setInputFiles(file("unknown.png"))
  await send.click()
  const unknown = page.locator(".message--failed").filter({hasText:"unknown.png"})
  await unknown.waitFor()
  await input.setInputFiles({...file("refused.png"),buffer:Buffer.alloc(1048577)})
  await send.click()
  const refused = page.locator(".message--failed").filter({hasText:"refused.png"})
  await refused.waitFor()
  assert.match(await status.textContent(),/Could not confirm delivery/)
  await unknown.getByRole("button",{name:"Dismiss"}).click()
  assert.equal(await status.textContent(),"")
  await refused.getByRole("button",{name:"Dismiss"}).click()
  fault = null
  const stream = body => route => route.fulfill({contentType:"text/vnd.turbo-stream.html",body})
  const previous = await picture.evaluate(link => link.closest("article").outerHTML)
  for (const [name, refuse] of [
    ["offline.png",route => route.abort()],
    ["stale-form.png",route => route.fulfill({status:403})],
    ["gone.png",route => route.fulfill({status:404})],
    ["expired.png",route => route.fulfill({status:302,headers:{Location:url+"/session/new"}})],
    ["empty.png",route => route.fulfill({status:204})],
    ["blank-stream.png",stream("")],
    ["stale-stream.png",stream(`<turbo-stream action="append" target="messages_room_1"><template>${previous}</template></turbo-stream>`)]
  ]) {
    fault = refuse
    await input.setInputFiles(file(name))
    await send.click()
    const failed = page.locator(".message--failed").filter({hasText:name})
    if (name === "stale-form.png") {
      await failed.waitFor()
      assert.match(await status.textContent(), /reload/i)
    }
    await failed.getByRole("button",{name:"Dismiss"}).click()
    assert.equal(await status.textContent(),"")
    assert.equal(page.url(),url+"/rooms/1")
  }
  fault = null
  // Let the server revoke access while the upload is in flight. Keep the
  // original browser cookies so the final POST reaches authentication.
  const elsewhere = await api.newContext({storageState:await context.storageState()})
  async function leaveRoom() {
    const csrf = await page.locator("form:has(#composer) [name=authenticity_token]").inputValue()
    const response = await elsewhere.post(url+"/rooms/closeds/"+privateRoom, {
      form: {_method:"PUT", authenticity_token:csrf, "room[name]":"Private", "user_ids[]":"2"},
      maxRedirects:0
    })
    assert.equal(response.status(),302)
  }
  for (const [room,revoke,name,code] of [
    [privateRoom,leaveRoom,"revoked.png",404],
    [2,()=>deleteFrom(page, elsewhere, "/rooms/2"),"removed.png",404],
    [1,()=>deleteFrom(page, elsewhere, "/session"),"logout.png",303]
  ]) {
    const path = url+"/rooms/"+room
    await page.goto(path)
    await editor.waitFor()
    await input.setInputFiles(file(name))
    const response = page.waitForResponse(r => r.url() === path+"/messages" && r.request().method() === "POST")
    await nextPost(page, path+"/messages", async route => {
      await revoke()
      await route.continue()
    })
    await send.click()
    assert.equal((await response).status(),code)
    await page.locator(".message--failed").filter({hasText:name}).waitFor()
    if (code === 404) {
      await page.getByRole("status").filter({hasText:"This room was deleted"}).waitFor()
      assert.equal(await page.locator("form:has(#composer)").count(),0)
    }
    assert.equal(page.url(),path)
  }
  await elsewhere.dispose()
  assert.deepEqual(errors,[])
} finally {
  await browser.close()
}
