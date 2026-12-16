import assert from "node:assert/strict"
import {createRequire} from "node:module"
const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage()
  page.setDefaultTimeout(6000)
  const url = process.argv[2]
  page.on("pageerror", e => console.error(e))
  await page.goto(url)
  await page.waitForFunction(() => document.querySelector("trix-editor").editor)
  const attach = async buffer => {
    const [picker] = await Promise.all([
      page.waitForEvent("filechooser"),
      page.locator('[data-trix-action="attachFiles"]').click()
    ])
    await picker.setFiles({name:"green.png",mimeType:"image/png",buffer})
  }
  const save = page.getByRole("button",{name:"Save gallery"})
  await attach(Buffer.from("invalid image"))
  await page.locator("output").getByText("Photo upload failed.").waitFor()
  await page.waitForFunction(() => document.querySelectorAll("trix-editor figure").length === 2)
  let release
  const hold = new Promise(resolve => {release=resolve})
  await page.route(/\/(uploads|inventory)\//,async route => {
    await hold
    await route.continue()
  })
  const put = page.waitForRequest(r => r.method()==="PUT")
  await attach(Buffer.from(process.argv[3],"base64"))
  await put
  assert.equal(await save.isDisabled(),true)
  release()
  await page.waitForFunction(() => document.querySelector("#body").value.includes("upload:"))
  const img = page.locator('trix-editor img[src*="/preview/"]')
  await img.click()
  const field = page.locator("figcaption textarea:not(.trix-autoresize-clone)")
  await field.fill("New tea")
  await field.press("Enter")
  await page.waitForFunction(() => document.querySelector("#body").value.includes("New tea"))
  const post = async status => {
    const [res] = await Promise.all([
      page.waitForResponse(r => r.request().method()==="POST" && r.url()===url),
      save.click()
    ])
    assert.equal(res.status(),status)
  }
  const denied = await page.evaluate(async () => {
    const form = document.querySelector("form")
    const r = await fetch(location.pathname,{method:"POST",headers:{"X-Revoked":"yes"},body:new URLSearchParams(new FormData(form))})
    return r.status
  })
  assert.equal(denied,404)
  await post(303)
  await page.waitForFunction(() => {
    const imgs=[...document.querySelectorAll("trix-editor img")]
    return imgs.length===3 && imgs.every(img=>img.naturalWidth>0 && img.src.includes("/photos/"))
  })
  assert.equal((await page.locator("#body").inputValue()).includes("upload:"),false)
  const edited = await page.locator("#body").inputValue()
  await page.getByText("View gallery").click()
  await page.locator("article figcaption").getByText("New tea").waitFor()
  assert.equal(await page.locator("article figure").count(),3)
  process.stdout.write(edited)
} finally {
  await browser.close()
}
