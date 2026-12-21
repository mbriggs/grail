import assert from "node:assert/strict"
import {mediaEngine as engine, launchMedia} from "../../testdata/browser.mjs"
import {nextPost, transferFiles} from "./actions.mjs"

const [url,token] = process.argv.slice(2)
const browser = await launchMedia()
try {
  const context = await browser.newContext()
  await context.addCookies([{url,name:"session_token",value:token}])
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  const errors = []
  page.on("pageerror", error => errors.push(error))
  let uploads = 0
  await page.route("**/rooms/1/messages", async route => {
    if (route.request().method() !== "POST") return route.continue()
    uploads++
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
  // Lazy loading can start after the file picker returns. Firefox rejects
  // decode() if the image request hasn't started yet.
  await page.waitForFunction(image => image.naturalWidth > 0, kept)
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
  for (const text of ["bad.png","big.png is larger than 1 MB"]) {
    await page.locator(".message--failed").filter({hasText:text}).waitFor()
  }
  const postWithPicture = page.locator('article:has(a.message-file[download="picture.png"])')
  const picture = postWithPicture.locator("a.message-file")
  await picture.locator("img").evaluate(img=>img.decode())
  assert.equal(await postWithPicture.locator("message-file .reply").count(),0)
  for (const name of ["big.png","bad.png"]) {
    await page.locator(".message--failed").filter({hasText:name}).getByRole("button",{name:"Dismiss"}).click()
    assert.equal((await status.textContent()).includes("Could not confirm delivery"),name==="big.png")
  }
  assert.equal(uploads,2)
  assert.equal(await page.locator("article").count(),1)
  const original = await context.request.get(url+await picture.getAttribute("href"))
  assert.deepEqual(await original.body(),icon)
  // A shared file card needs the reader’s origin, including its port.
  async function copyFileLink() {
    await page.evaluate(() => {
      window.copied = null
      Object.defineProperty(navigator,"clipboard",{configurable:true,value:{
        writeText: async text => { window.copied = text }
      }})
    })
    await postWithPicture.getByRole("button",{name:"Message options"}).click()
    await postWithPicture.getByRole("button",{name:"Copy link"}).click()
    await postWithPicture.getByRole("button",{name:"Copied"}).waitFor()
    const id = await postWithPicture.getAttribute("data-message-id")
    assert.equal(await page.evaluate(() => window.copied),url+"/rooms/1/@"+id)
    await page.keyboard.press("Escape")
  }
  await copyFileLink()
  await page.addInitScript(() => {
    window.shares = []
    navigator.canShare = ({title,files:[file]}) => {
      window.shareProbe = [title,file.name,file.type]
      return file.type === "image/png"
    }
    navigator.share = async ({title,files:[file]}) => {
      if (window.refuse) throw new DOMException("Share dismissed", window.refuse)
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
  await copyFileLink()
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
    await page.emulateMedia({colorScheme:width === 390 ? "dark" : "light"})
    await editor.focus()
    await picture.locator("img").evaluate(img=>img.decode())
    await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))))
    assert.equal(await page.locator(".room-header h1").count(),1)
    const composer = await editor.boundingBox()
    assert.ok(composer.y>720 && composer.y+composer.height<=844)
    const box = await picture.locator("img").boundingBox()
    assert.ok(box.x>=0 && box.x+box.width<=width+1)
    // Firefox reports 155.99998474121094 for a 156px image via Playwright.
    assert.deepEqual(await picture.locator("img").evaluate(img => [img.offsetWidth,img.offsetHeight]),[142,156])
    if (engine === "chromium") assert.deepEqual([box.width,box.height],[142,156])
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
    const cells = await menu.locator(".quick-boosts > *").evaluateAll(items => items.map(item => item.offsetWidth))
    assert.equal(cells.length,9)
    assert.ok(Math.max(...cells) - Math.min(...cells) <= 1, String(cells))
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
  assert.equal(await viewer.locator("img").evaluate(img=>img.currentSrc),await picture.evaluate(link=>link.href))
  const imageBox = await viewer.locator("img").boundingBox()
  assert.ok(Math.abs(imageBox.y + imageBox.height / 2 - 422) < 2)
  const download = viewer.getByRole("link",{name:"Download file"})
  const close = viewer.getByRole("button",{name:"Close image viewer"})
  for (const width of [1280,390]) {
    await page.setViewportSize({width,height:844})
    await page.emulateMedia({colorScheme:width === 390 ? "dark" : "light"})
    for (const control of [close, download, share]) {
      await control.click({trial:true})
      const box = await control.evaluate(node => ({
        width: node.offsetWidth, height: node.offsetHeight,
        icon: parseFloat(getComputedStyle(node, "::before").width),
        overflow: node.scrollHeight > node.clientHeight
      }))
      assert.ok(box.width >= 40 && box.width <= 48 && box.width === box.height, JSON.stringify(box))
      assert.ok(box.icon >= 20 && !box.overflow, JSON.stringify(box))
    }
    assert.ok((await download.boundingBox()).y > 750)
    if (process.env.ONCE_CAPTURE) await page.screenshot({path:process.env.ONCE_CAPTURE+"viewer-"+width+".png"})
    // A room form rule once made both buttons white on white while
    // Download, a link, remained legible.
    const colors = control => control.evaluate(node => {
      const {color,backgroundColor} = getComputedStyle(node)
      return [color,backgroundColor]
    })
    const palette = await colors(download)
    assert.notEqual(palette[0],palette[1])
    for (const button of [close,share]) assert.deepEqual(await colors(button),palette)
  }
  assert.equal(await download.getAttribute("download"),"picture.png")
  // Hold the second half of a real response until the first half is painted.
  await download.evaluate(link => {
    const get = window.fetch
    window.fetch = async (url, options) => {
      if (url !== link.href) return get(url, options)
      window.fetch = get
      const response = await get(url, options)
      const bytes = new Uint8Array(await response.arrayBuffer())
      const half = Math.ceil(bytes.length / 2)
      return new Response(new ReadableStream({
        start(controller) {
          controller.enqueue(bytes.slice(0,half))
          window.finishDownload = () => {
            controller.enqueue(bytes.slice(half))
            controller.close()
          }
        }
      }), {headers:response.headers})
    }
  })
  const idleBox = await share.boundingBox()
  await share.click()
  const halfway = viewer.getByRole("button",{name:"Downloading… 50%"})
  assert.deepEqual(await halfway.boundingBox(),idleBox)
  assert.equal(await halfway.evaluate(el => el.style.getPropertyValue("--progress")), "50%")
  await page.evaluate(() => window.finishDownload())
  await assertShared("picture.png",icon)
  await close.click()
  await page.locator("dialog.lightbox").waitFor({state:"detached"})
  await picture.click()
  await share.waitFor()
  let downloads = 0
  await page.route(/\/attachment\?file=[a-f0-9]{32}$/, route => {
    if (route.request().resourceType() !== "fetch") return route.continue()
    downloads++
    if (downloads === 1) return route.fulfill({status:404})
    return route.continue()
  })
  await page.setViewportSize({width:320,height:568})
  const shareBounds = await share.boundingBox()
  await share.click()
  await page.evaluate(()=>window.refuse = "NotAllowedError")
  const failedShare = viewer.getByText("Couldn't share this file")
  const failureBox = await failedShare.boundingBox()
  assert.deepEqual(await viewer.getByRole("button",{name:"Couldn't share this file"}).boundingBox(),shareBounds)
  if (process.env.ONCE_CAPTURE) await page.screenshot({path:process.env.ONCE_CAPTURE+"viewer-320.png"})
  assert.ok(failureBox.x + failureBox.width < (await close.boundingBox()).x, "Share overlaps Close")
  await failedShare.click()
  await ready.waitFor()
  assert.deepEqual(await ready.boundingBox(),shareBounds)
  await page.setViewportSize({width:390,height:844})
  await page.evaluate(()=>window.refuse = false)
  await ready.click()
  await share.click()
  assert.equal(downloads,2)
  await assertShared("picture.png",icon)
  await page.evaluate(()=>window.refuse = "NotAllowedError")
  await share.click()
  await ready.waitFor()
  // A second refusal ends this attempt. Cancelling the next sheet should
  // restore the ordinary button and discard the downloaded bytes.
  await ready.click()
  await failedShare.waitFor()
  assert.equal(downloads,3)
  await page.evaluate(()=>window.refuse = "AbortError")
  await failedShare.click()
  await share.waitFor()
  assert.equal(downloads,4)
  assert.equal(await page.evaluate(()=>shares.length),0)
  await page.evaluate(()=>window.refuse = "NotAllowedError")
  await share.click()
  await ready.waitFor()
  assert.equal(downloads,5)
  await page.keyboard.press("Escape")
  await page.locator("dialog.lightbox").waitFor({state:"detached"})
  await picture.click()
  await share.waitFor()
  async function interruptShare(control, interrupt) {
    const paused = Promise.withResolvers()
    await page.route(/\/attachment\?file=[a-f0-9]{32}$/, async route => {
      await paused.promise
      await route.continue()
    }, {times:1})
    const pending = page.waitForRequest(req => req.resourceType()==="fetch" && req.url().includes("/attachment?file="))
    const bounds = await control.boundingBox()
    await control.click()
    const request = await pending
    try {
      const busy = page.getByRole("button",{name:"Downloading…",exact:true})
      assert.equal(await busy.getAttribute("aria-busy"), "true")
      if (control === share) {
        assert.deepEqual(await busy.boundingBox(),bounds)
        await page.emulateMedia({reducedMotion:"reduce"})
        await busy.getByText("Downloading…").waitFor()
        assert.equal(await busy.evaluate(el => getComputedStyle(el,"::before").animationName),"none")
        await page.emulateMedia({reducedMotion:"no-preference"})
      }
      await Promise.all([page.waitForEvent("requestfailed", req => req === request), interrupt()])
    } finally {
      paused.resolve()
    }
    await page.locator("dialog.lightbox").waitFor({state:"detached"})
    await page.locator("message-actions .share-file").waitFor({state:"detached"})
    assert.equal(await page.evaluate(() => shares.length),0)
  }
  await interruptShare(share, () => close.click())
  // The menu is reused. Closing it must cancel a slow download and
  // discard any bytes waiting for a second tap before the next opening.
  const openMenu = () => postWithPicture.getByRole("button",{name:"Message options"}).click()
  const fileMenu = postWithPicture.locator("message-actions")
  const menuShare = fileMenu.getByRole("button",{name:"Share",exact:true})
  await openMenu()
  await interruptShare(menuShare, () => page.keyboard.press("Escape"))
  await openMenu()
  await menuShare.click()
  await fileMenu.getByRole("button",{name:"Ready, tap to share"}).waitFor()
  await page.keyboard.press("Escape")
  await openMenu()
  await menuShare.waitFor()
  assert.equal(await fileMenu.locator(".share-file").count(),1)
  await page.keyboard.press("Escape")
  await editor.pressSequentially("Notes for the team")
  assert.ok(await transferFiles(editor, "paste", "extra.txt", "paste.txt"))
  await page.getByRole("button",{name:"Remove paste.txt"}).waitFor()
  assert.ok(await transferFiles(editor, "drop", "drop.txt"))
  await page.getByRole("button",{name:"Remove drop.txt"}).waitFor()
  assert.equal(await editor.innerText(),"Notes for the team")
  await page.getByRole("button",{name:"Remove extra.txt"}).click()
  assert.equal(await picked.locator("img").count(),0)
  // Hold the first file on the wire. Text must arrive independently,
  // while the remaining files wait their turn in filename order.
  const resumeFiles = Promise.withResolvers()
  const uploading = []
  const hold = async route => {
    if (route.request().headers()["content-type"]?.startsWith("multipart/form-data")) {
      uploading.push(route.request().postDataBuffer().toString().match(/filename="([^"]+)"/)[1])
      if (uploading.length === 1) await resumeFiles.promise
    }
    await route.fallback()
  }
  await page.route("**/rooms/1/messages", hold)
  const sent = page.locator("article").filter({hasText:"Notes for the team"})
  try {
    await send.click()
    await sent.waitFor()
    assert.deepEqual(uploading, ["drop.txt"])
    // A pending upload must not suppress draft recovery on the next text send.
    await nextPost(page, "**/rooms/1/messages", route => route.fulfill({status:503}))
    await editor.pressSequentially("Recover this draft")
    await send.click()
    await page.locator(".message--failed").getByRole("button",{name:"Dismiss"}).click()
    await editor.getByText("Recover this draft").waitFor()
    assert.equal(await page.locator("#composer-frame").getAttribute("aria-busy"), "true")
    await editor.press("ControlOrMeta+a")
    await editor.press("Backspace")
  } finally {
    resumeFiles.resolve()
  }
  for (const name of ["paste","drop"]) await page.locator('article a[download="'+name+'.txt"]').waitFor()
  await page.unroute("**/rooms/1/messages", hold)
  await page.locator("#composer-frame[aria-busy]").waitFor({state:"detached"})
  assert.deepEqual(uploading, ["drop.txt", "paste.txt"])
  const notes = page.locator("#"+await sent.getAttribute("id"))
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
  // A positive file probe alone must never hide the only working action.
  await page.evaluate(() => { window.savedShare = navigator.share; navigator.share = undefined })
  await picture.click()
  await viewer.waitFor()
  assert.ok(await download.isVisible(), "Download hidden without a share sheet")
  assert.equal(await share.count(),0)
  await close.click()
  await page.evaluate(() => { navigator.share = window.savedShare })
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
  // A second client adds a file while this reader has the text menu open.
  const options = notes.getByRole("button",{name:"Message options"})
  await options.click()
  const menu = notes.locator(".message__actions-menu")
  await menu.getByRole("button",{name:"Reply"}).waitFor()
  const path = await notes.getByText("View message").getAttribute("href")
  const csrf = await page.locator("form:has(#composer) [name=authenticity_token]").inputValue()
  const result = await context.request.patch(url+path,{maxRedirects:0,multipart:{
    authenticity_token:csrf, "message[attachment]":file("added.png")
  }})
  assert.equal(result.status(),302)
  await notes.locator('a[download="added.png"]').waitFor()
  await menu.waitFor({state:"hidden"})
  assert.doesNotMatch(await notes.locator("message-content").textContent(), /Notes for the team/)
  assert.equal(await notes.locator("message-file .reply").count(),0)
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
  await notes.locator('a[download="added.png"]').waitFor()
  await editor.press("ArrowUp")
  await panel.locator('a[download="other.png"]').waitFor()
  await editor.press("ArrowUp")
  assert.ok(await panel.getByRole("link",{name:"Close editor and discard changes"}).evaluate(a=>a===document.activeElement))
  // A tab can miss the replacement stream. Its old links must never
  // download the new bytes under the old name or silently switch images.
  const stale = await picture.evaluate(a => [a.href, a.querySelector("img").src])
  await picture.click()
  await interruptShare(share, async () => {
    const changed = await context.request.patch(stale[0].split("/attachment")[0],{maxRedirects:0,multipart:{
      authenticity_token:csrf, "message[attachment]":{...file("updated.png"),buffer:other}
    }})
    assert.equal(changed.status(),302)
    await page.locator('article a.message-file[download="updated.png"]').waitFor()
  })
  for (const old of stale) {
    assert.equal((await context.request.get(old)).status(),404,old)
  }
  await page.reload()
  const updated = page.locator('article a.message-file[download="updated.png"]')
  await updated.locator("img").evaluate(img=>img.decode())
  assert.deepEqual(await (await context.request.get(await updated.evaluate(a=>a.href))).body(),other)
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
  // A room switch keeps submitted files queued for their original room.
  // Neither the upload progress nor the stream response belongs in HQ.
  const resume = Promise.withResolvers()
  await nextPost(page, "**/rooms/1/messages", async route => {
    await resume.promise
    await route.continue()
  })
  const originalForm = await page.locator("#composer-frame").elementHandle()
  const started = page.waitForRequest(r => r.method() === "POST" && r.url().endsWith("/rooms/1/messages"))
  await input.setInputFiles([file("first.png"), file("second.png")])
  await send.click()
  await started
  try {
    await page.locator('#rooms [data-room="2"] a').click()
    await page.locator('form[action="/rooms/2/messages"] #composer').waitFor()
  } finally {
    resume.resolve()
  }
  await page.waitForFunction(form => !form.hasAttribute("aria-busy"), originalForm)
  assert.equal(await page.locator("#outbox > *, article a.message-file").count(),0)
  await page.locator('#rooms [data-room="1"] a').click()
  for (const name of ["first","second"]) await page.locator(`article a[download="${name}.png"]`).waitFor()
  assert.deepEqual(errors,[])
} finally {
  await browser.close()
}
