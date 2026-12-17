import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url,token] = process.argv.slice(2)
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
  await editor.waitFor()
  const icon = await (await context.request.get(url+"/assets/campfire-icon.png")).body()
  const file = name => ({name,mimeType:"image/png",buffer:icon})
  await input.setInputFiles([file("picture.png"),file("bad.png"),file("skip.png"),{...file("big.png"),buffer:Buffer.alloc(1048577)}])
  await page.getByRole("button",{name:"Remove skip.png"}).click()
  await send.click()
  for (const text of ["bad.png","big.png is larger than 1 MiB"]) {
    await page.locator(".message--failed").filter({hasText:text}).waitFor()
  }
  const picture = page.locator('article a[download="picture.png"]')
  await picture.locator("img").evaluate(img=>img.decode())
  assert.equal(uploads,2)
  assert.equal(await page.locator("article").count(),1)
  const original = await context.request.get(url+await picture.getAttribute("href"))
  assert.deepEqual(await original.body(),icon)
  await page.reload()
  await editor.waitFor()
  for (const width of [1280,390]) {
    await page.setViewportSize({width,height:844})
    await picture.locator("img").evaluate(img=>img.decode())
    await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))))
    assert.equal(await page.locator("main > h2").count(),1)
    const composer = await editor.boundingBox()
    assert.ok(composer.y>720 && composer.y+composer.height<=844)
    const box = await picture.locator("img").boundingBox()
    assert.ok(box.x>=0 && box.x+box.width<=width+1)
    if (process.env.ONCE_CAPTURE) await page.screenshot({path:process.env.ONCE_CAPTURE+"attachment-"+width+".png"})
  }
  await page.getByRole("button",{name:"Reply"}).click()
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
  await send.click()
  for (const name of ["paste","drop"]) await page.locator('article a[download="'+name+'.txt"]').waitFor()
  await page.locator("article blockquote").filter({hasText:"picture.png"}).waitFor()
  assert.equal(uploads,5)
  for (const [name, refuse] of [
    ["offline.png",route => route.abort()],
    ["gone.png",route => route.fulfill({status:404})],
    ["expired.png",route => route.fulfill({status:302,headers:{Location:url+"/session/new"}})],
    ["empty.png",route => route.fulfill({status:204})]
  ]) {
    fault = refuse
    await input.setInputFiles(file(name))
    await send.click()
    const failed = page.locator(".message--failed").filter({hasText:name})
    await failed.getByRole("button",{name:"Dismiss"}).click()
    assert.equal(page.url(),url+"/rooms/1")
  }
  assert.deepEqual(errors,[])
} finally {
  await browser.close()
}
