import {deleteFrom, messageAction} from "./actions.mjs"
import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium, request:api} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url,token,privateRoom] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const context = await browser.newContext()
  await context.addCookies([{url,name:"session_token",value:token}])
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  const errors = []
  page.on("pageerror", error => errors.push(error))
  let uploads = 0
  let fault
  await page.route("**/rooms/1/messages", async route => {
    if (route.request().method() !== "POST") return route.continue()
    uploads++
    if (fault) return fault(route)
    if (uploads === 1) return route.fulfill({status:422})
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
  const picked = page.locator("#picked-files")
  const localImage = name => picked.getByRole("button",{name:"Remove "+name}).locator("img")
  await input.setInputFiles([file("picture.png"),file("skip.png")])
  assert.equal(await picked.locator("img").count(),2)
  const kept = await localImage("picture.png").elementHandle()
  const removed = await localImage("skip.png").getAttribute("src")
  const source = await kept.evaluate(async image => {
    await image.decode()
    return image.src
  })
  assert.match(source,/^blob:/)
  assert.equal(await kept.evaluate(image => getComputedStyle(image).objectFit),"cover")
  await input.setInputFiles([file("bad.png"),{...file("big.png"),buffer:Buffer.alloc(1048577)}])
  assert.equal(await picked.locator("img").count(),3)
  assert.ok(await kept.evaluate(image => image.isConnected))
  assert.deepEqual(await picked.getByRole("button").evaluateAll(nodes => nodes.map(node => node.ariaLabel)),
    ["Remove bad.png","Remove big.png","Remove picture.png","Remove skip.png"])
  const available = url => page.evaluate(url => fetch(url).then(r => r.ok, () => false),url)
  await page.getByRole("button",{name:"Remove skip.png"}).click()
  assert.equal(await available(removed),false)
  assert.equal(await available(source),true)
  assert.equal(uploads,0)
  await send.click()
  assert.equal(await available(source),false)
  for (const text of ["bad.png","big.png is larger than 1 MiB"]) {
    await page.locator(".message--failed").filter({hasText:text}).waitFor()
  }
  const postWithPicture = page.locator('article:has(a.message-file[download="picture.png"])')
  const picture = postWithPicture.locator("a.message-file")
  await picture.locator("img").evaluate(img=>img.decode())
  for (const name of ["big.png","bad.png"]) {
    await page.locator(".message--failed").filter({hasText:name}).getByRole("button",{name:"Dismiss"}).click()
    assert.equal((await status.textContent()).includes("Could not confirm delivery"),name==="big.png")
  }
  assert.equal(uploads,2)
  assert.equal(await page.locator("article").count(),1)
  const original = await context.request.get(url+await picture.getAttribute("href"))
  assert.deepEqual(await original.body(),icon)
  await page.addInitScript(() => {
    window.shares = []
    navigator.canShare = ({title,files:[file]}) => {
      window.shareProbe = [title,file.name,file.type]
      return file.type === "image/png"
    }
    navigator.share = async ({title,files:[file]}) => {
      if (window.refuse) throw new DOMException("Tap again", "NotAllowedError")
      window.shares.push({title,file})
      await new Promise(resolve => window.finishShare = resolve)
    }
  })
  // Reserve the same space before the lazy thumbnail arrives as Once.
  const thumbnail = /\/attachment\?file=[a-f0-9]{32}&preview$/
  const pendingImage = Promise.withResolvers()
  await page.route(thumbnail, async route => {
    await pendingImage.promise
    await route.continue()
  })
  await page.reload({waitUntil:"domcontentloaded"})
  await editor.waitFor()
  const pendingSize = await picture.locator("img").evaluate(img => [img.naturalWidth,img.offsetWidth,img.offsetHeight])
  pendingImage.resolve()
  await picture.locator("img").evaluate(img=>img.decode())
  await page.unroute(thumbnail)
  assert.deepEqual(pendingSize,[0,142,156])
  async function assertShared(name,bytes) {
    await page.waitForFunction(() => shares.length > 0)
    const metadata = [name,name,"image/png"]
    assert.deepEqual(await page.evaluate(() => shareProbe),metadata)
    assert.deepEqual(await page.evaluate(() => shares.map(({title,file}) => [title,file.name,file.type])),[metadata])
    assert.deepEqual(Buffer.from(await page.evaluate(async()=>Array.from(new Uint8Array(await shares[0].file.arrayBuffer())))),bytes)
    await page.evaluate(() => { finishShare(); shares.length = 0; window.shareProbe = null })
  }
  for (const width of [1280,390]) {
    await page.setViewportSize({width,height:844})
    await picture.locator("img").evaluate(img=>img.decode())
    await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))))
    assert.equal(await page.locator(".room-header h1").count(),1)
    const composer = await editor.boundingBox()
    assert.ok(composer.y>720 && composer.y+composer.height<=844)
    const box = await picture.locator("img").boundingBox()
    assert.ok(box.x>=0 && box.x+box.width<=width+1)
    assert.deepEqual([box.width,box.height],[142,156])
    const card = page.locator("article.message")
    const clock = card.locator("time")
    const actual = await clock.textContent()
    for (const time of [actual,"10:48 PM"]) {
      await clock.evaluate((el,value)=>el.textContent=value,time)
      const bounds = await card.boundingBox()
      assert.ok(Math.abs(bounds.width-box.width) < 1,JSON.stringify({bounds,box,time}))
    }
    await clock.evaluate((el,value)=>el.textContent=value,actual)
    if (process.env.ONCE_CAPTURE) await page.screenshot({path:process.env.ONCE_CAPTURE+"attachment-"+width+".png"})
    await page.getByRole("button",{name:"Message options"}).click()
    const menu = page.locator(".message__actions-menu")
    await menu.waitFor()
    assert.equal(await menu.getByRole("link",{name:"Download"}).evaluate(a=>a.href),await picture.evaluate(a=>a.href))
    assert.equal(await menu.getByRole("button",{name:"Reply"}).count(),0)
    const menuShare = menu.getByRole("button",{name:"Share",exact:true})
    await menuShare.click({trial:true})
    const bounds = await menu.boundingBox()
    assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= width && bounds.y >= 0 && bounds.y + bounds.height <= 844)
    if (process.env.ONCE_CAPTURE) await page.screenshot({path:process.env.ONCE_CAPTURE+"menu-"+width+".png"})
    await menuShare.click()
    await assertShared("picture.png",icon)
    await page.keyboard.press("Escape")
    await menu.waitFor({state:"hidden"})
  }
  const viewer = page.getByRole("dialog",{name:/Image Viewer/})
  const share = viewer.getByRole("button",{name:"Share file",exact:true})
  const ready = viewer.getByRole("button",{name:"Ready, tap to share"})
  await picture.click()
  await viewer.locator("img").evaluate(img=>img.decode())
  const imageBox = await viewer.locator("img").boundingBox()
  assert.ok(Math.abs(imageBox.y + imageBox.height / 2 - 422) < 2)
  const download = viewer.getByRole("link",{name:"Download file"})
  const close = viewer.getByRole("button",{name:"Close image viewer"})
  for (const control of [close, download, share]) await control.click({trial:true})
  assert.ok((await download.boundingBox()).y > 750)
  if (process.env.ONCE_CAPTURE) await page.screenshot({path:process.env.ONCE_CAPTURE+"viewer-390.png"})
  assert.equal(await download.getAttribute("download"),"picture.png")
  let downloads = 0
  await page.route(/\/attachment\?file=[a-f0-9]{32}$/, route => {
    if (route.request().resourceType() !== "fetch") return route.continue()
    downloads++
    if (downloads === 1) return route.fulfill({status:404})
    return route.continue()
  })
  await share.click()
  await page.evaluate(()=>window.refuse = true)
  await viewer.getByText("Couldn't share this file").click()
  await ready.waitFor()
  await page.evaluate(()=>window.refuse = false)
  await ready.click()
  await share.click()
  assert.equal(downloads,2)
  await assertShared("picture.png",icon)
  await page.evaluate(()=>window.refuse = true)
  await share.click()
  await ready.waitFor()
  await page.keyboard.press("Escape")
  await page.locator("dialog.lightbox").waitFor({state:"detached"})
  await picture.click()
  await share.waitFor()
  const pending = page.waitForRequest(req => req.resourceType()==="fetch" && req.url().includes("/attachment?file="))
  let release
  const paused = new Promise(resolve => release = resolve)
  await page.route(/\/attachment\?file=[a-f0-9]{32}$/, async route => {
    await paused
    await route.continue()
  }, {times:1})
  await share.click()
  const request = await pending
  const cancelled = page.waitForEvent("requestfailed", req => req === request)
  await close.click()
  try {
    await cancelled
  } finally {
    release()
  }
  await page.locator("dialog.lightbox").waitFor({state:"detached"})
  const reply = page.getByRole("button",{name:"Reply"})
  // An old lookup must not restore a quote after editing, even if the
  // composer has returned to the same empty value.
  for (const {clear,failed} of [{clear:false},{clear:true},{clear:true,failed:true}]) {
    const held = Promise.withResolvers()
    await page.route("**/attachment?file=*&quote=*", async route => {
      await held.promise
      if (failed) return route.fulfill({status:404})
      await route.continue()
    },{times:1})
    const lookup = page.waitForRequest(req=>req.url().includes("&quote="))
    await reply.click()
    await lookup
    try {
      await editor.pressSequentially("Keep typing")
      assert.ok(await reply.isDisabled())
      if (clear) await clearDraft()
    } finally {
      held.resolve()
    }
    await page.locator(".reply:enabled").waitFor()
    assert.equal((await editor.textContent()).trim(),clear ? "" : "Keep typing")
    assert.doesNotMatch(await status.textContent(), /Could not quote/)
    if (!clear) await clearDraft()
  }
  async function clearDraft() {
    await editor.press("ControlOrMeta+a")
    await editor.press("Backspace")
    await page.waitForFunction(() => document.querySelector("#composer").isBlank)
  }
  await reply.click()
  await editor.locator("blockquote").filter({hasText:"picture.png"}).waitFor()
  assert.equal((await editor.locator("blockquote").textContent()).trim(),"picture.png")
  assert.equal(await editor.locator("img").count(),0)
  for (const type of ["paste","drop"]) {
    await editor.evaluate((node,type)=>{
      const files = new DataTransfer()
      files.items.add(new File(["hello"],type+".txt",{type:"text/plain"}))
      node.dispatchEvent(type==="paste" ? new ClipboardEvent(type,{bubbles:true,cancelable:true,clipboardData:files}) :
        new DragEvent(type,{bubbles:true,cancelable:true,dataTransfer:files}))
    },type)
    await page.getByRole("button",{name:"Remove "+type+".txt"}).waitFor()
  }
  assert.equal(await picked.locator("img").count(),0)
  await send.click()
  for (const name of ["paste","drop"]) await page.locator('article a[download="'+name+'.txt"]').waitFor()
  await page.locator("article blockquote").filter({hasText:"picture.png"}).waitFor()
  const preview = page.locator("article blockquote .quoted-file img").first()
  await preview.evaluate(img=>img.decode())
  assert.match(await preview.getAttribute("src"), /attachment\?preview&file=[a-f0-9]{32}$/)
  const pinned = await preview.getAttribute("src")
  const quoted = page.locator("article").filter({has:page.locator(".quoted-file")})
  await messageAction(quoted, "Edit message")
  const edit = page.locator("article lexxy-editor [contenteditable=true]")
  await edit.locator("blockquote").filter({hasText:"picture.png"}).waitFor()
  await edit.press("Control+End")
  await edit.pressSequentially("Still here")
  await edit.press("Control+Enter")
  await quoted.filter({hasText:"Still here"}).waitFor()
  assert.equal(await preview.getAttribute("src"), pinned)
  assert.equal(uploads,5)
  // The server limit can change while a tab remains open.
  await input.evaluate(node => node.dataset.limit = "0")
  await input.setInputFiles({...file("stale-limit.png"),buffer:Buffer.alloc(1048577)})
  await send.click()
  const rejected = page.locator(".message--failed").filter({hasText:"stale-limit.png"})
  await rejected.waitFor()
  assert.match(await rejected.textContent(), /Attachment is larger than 1 MB/)
  assert.equal(await status.textContent(),"")
  assert.equal(uploads,6)
  await rejected.getByRole("button",{name:"Dismiss"}).click()
  await input.evaluate(node => node.dataset.limit = "1048576")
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
  assert.equal(await page.getByRole("button",{name:"Share drop.txt"}).count(),0)
  // Apply the installed iOS layout in Chromium. This tests visibility,
  // not device detection or the native share sheet.
  const css = await (await context.request.get(url+"/assets/viewer.css")).text()
  const appStyle = await page.addStyleTag({content:css
    .replace("(display-mode: standalone)", "all")
    .replace("(-webkit-touch-callout: none)", "(display: block)")})
  assert.ok(await page.locator('article a.message-file[download="drop.txt"]').isVisible())
  await picture.click()
  await share.waitFor()
  assert.equal(await download.isVisible(),false)
  await close.click()
  await postWithPicture.getByRole("button",{name:"Message options"}).click()
  const actions = page.locator("message-actions:popover-open")
  await actions.getByRole("button",{name:"Share",exact:true}).waitFor()
  assert.equal(await actions.getByRole("link",{name:"Download"}).isVisible(),false)
  await page.keyboard.press("Escape")
  await appStyle.evaluate(node=>node.remove())
  // A refused share belongs to the open picture. Changing pictures must
  // discard both the old metadata and the bytes waiting for another tap.
  const other = await (await context.request.get(url+"/assets/app-icon-192.png")).body()
  assert.notDeepEqual(other,icon)
  await input.setInputFiles({...file("other.png"),buffer:other})
  await send.click()
  const next = page.locator('article a.message-file[download="other.png"]')
  await next.waitFor()
  await picture.click()
  await share.click()
  await ready.waitFor()
  await close.click()
  await page.evaluate(()=>window.refuse = false)
  await next.click()
  await share.click()
  await assertShared("other.png",other)
  await close.click()
  const stream = body => route => route.fulfill({contentType:"text/vnd.turbo-stream.html",body})
  const previous = await picture.evaluate(link => link.closest("article").outerHTML)
  for (const [name, refuse] of [
    ["offline.png",route => route.abort()],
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
    await failed.getByRole("button",{name:"Dismiss"}).click()
    assert.equal(await status.textContent(),"")
    assert.equal(page.url(),url+"/rooms/1")
  }
  fault = null
  // A second client adds a file while this reader has the text menu open.
  const options = quoted.getByRole("button",{name:"Message options"})
  await options.click()
  const menu = quoted.locator(".message__actions-menu")
  await menu.getByRole("button",{name:"Reply"}).waitFor()
  const path = await quoted.getByText("View message").getAttribute("href")
  const csrf = await page.locator("form:has(#composer) [name=authenticity_token]").inputValue()
  const result = await context.request.patch(url+path,{maxRedirects:0,multipart:{
    authenticity_token:csrf, "message[attachment]":file("added.png")
  }})
  assert.equal(result.status(),302)
  await quoted.locator('a[download="added.png"]').waitFor()
  await menu.waitFor({state:"hidden"})
  await quoted.getByRole("button",{name:"Reply"}).waitFor()
  await options.click()
  await menu.getByRole("link",{name:"Download"}).waitFor()
  assert.equal(await menu.getByRole("button",{name:"Reply"}).count(),0)
  // A bookmark to the editor has no room page to supply the viewer.
  const standalone = await context.newPage()
  standalone.setDefaultTimeout(5000)
  await standalone.goto(url + path + "/edit")
  await standalone.locator("img.message__attachment").click()
  const lightbox = standalone.getByRole("dialog",{name:/Image Viewer/})
  await lightbox.waitFor()
  assert.equal(await lightbox.getByRole("link",{name:"Download file"}).getAttribute("download"),"added.png")
  await standalone.keyboard.press("Escape")
  const deleteFile = standalone.getByRole("button",{name:"Delete message"})
  standalone.once("dialog", dialog => dialog.dismiss())
  await deleteFile.click()
  assert.equal(standalone.url(),url+path+"/edit")
  const attachment = await standalone.locator("a.message-file").evaluate(a=>a.href)
  assert.equal((await context.request.get(attachment)).status(),200)
  await menu.getByRole("link",{name:"Edit message"}).click()
  const panel = page.locator(".message__body-content--editing")
  await panel.getByRole("button",{name:"Delete message"}).waitFor()
  assert.equal(await panel.locator("textarea, lexxy-editor, .reply:visible").count(),0)
  await panel.locator('a[download="added.png"] img').waitFor()
  assert.equal(await page.locator("#image-viewer").count(),1)
  await panel.locator("img").evaluateAll(images=>Promise.all(images.map(img=>img.decode())))
  for (const width of [390,1280]) {
    await page.setViewportSize({width,height:844})
    const remove = panel.getByRole("button",{name:"Delete message"})
    await remove.click({trial:true})
    const panelImage = panel.locator("img.message__attachment")
    for (const control of [remove,panel.locator(".edit-close"),panelImage]) {
      const bounds = await control.boundingBox()
      if (control !== panelImage) assert.ok(bounds.width >= 40 && bounds.width <= 48, JSON.stringify(bounds))
      assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= width + 1, JSON.stringify(bounds))
    }
    if (process.env.ONCE_CAPTURE) await page.screenshot({path:process.env.ONCE_CAPTURE+"editor-"+width+".png"})
  }
  let confirmation
  page.once("dialog",dialog => {
    confirmation = dialog.message()
    return dialog.dismiss()
  })
  await panel.getByRole("button",{name:"Delete message"}).click()
  assert.equal(confirmation,"Are you sure you want to delete this message?")
  await panel.getByRole("link",{name:"Close editor and discard changes"}).click()
  await quoted.locator('a[download="added.png"]').waitFor()
  await editor.press("ArrowUp")
  await panel.locator('a[download="other.png"]').waitFor()
  await editor.press("ArrowUp")
  assert.ok(await panel.getByRole("link",{name:"Close editor and discard changes"}).evaluate(a=>a===document.activeElement))
  // A tab can miss the replacement stream. Its old links must never
  // download the new bytes under the old name or silently switch images.
  const stale = await picture.evaluate(a => [a.href, a.querySelector("img").src])
  const changed = await context.request.patch(stale[0].split("/attachment")[0],{maxRedirects:0,multipart:{
    authenticity_token:csrf, "message[attachment]":{...file("updated.png"),buffer:other}
  }})
  assert.equal(changed.status(),302)
  for (const old of [...stale, url+pinned]) {
    assert.equal((await context.request.get(old)).status(),404,old)
  }
  await page.reload()
  const updated = page.locator('article a.message-file[download="updated.png"]')
  await updated.locator("img").evaluate(img=>img.decode())
  assert.deepEqual(await (await context.request.get(await updated.evaluate(a=>a.href))).body(),other)
  await page.locator("article blockquote").filter({hasText:"[file unavailable]"}).waitFor()
  // The standalone page has no enclosing article for a stream to remove.
  const added = page.locator('article a.message-file[download="added.png"]')
  await added.waitFor()
  standalone.once("dialog", dialog => dialog.accept())
  await deleteFile.click()
  await standalone.waitForURL(url+"/rooms/1")
  await standalone.locator("#composer").waitFor()
  await added.waitFor({state:"detached"})
  assert.equal((await context.request.get(attachment)).status(),404)
  await standalone.close()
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
    await page.route(path+"/messages", async route => {
      if (route.request().method() !== "POST") return route.fallback()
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
