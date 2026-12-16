import assert from "node:assert/strict"
import {createRequire} from "node:module"
const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const context = await browser.newContext()
  context.setDefaultTimeout(5000)
  const url = process.argv[2]
  const page = await context.newPage()
  const stale = await context.newPage()
  const ready = async (p, count) => {
    await p.waitForFunction(n => {
      const images = [...document.querySelectorAll("trix-editor img")]
      return images.length === n && images.every(img => img.naturalWidth > 0)
    }, count)
  }
  const submit = async (p, status) => {
    const [response] = await Promise.all([
      p.waitForResponse(r => r.url() === url && r.request().method() === "POST"),
      p.getByRole("button", {name: "Save gallery"}).click()
    ])
    assert.equal(response.status(), status)
  }
  await page.goto(url)
  await ready(page, 2)
  await stale.goto(url)
  await ready(stale, 2)
  await page.bringToFront()
  const images = page.locator("trix-editor img")
  const captions = page.locator("trix-editor figcaption")
  assert.deepEqual(await captions.allTextContents(), ["Tea", "Cake"])
  await page.evaluate(() => {
    const editor = document.querySelector("trix-editor")
    editor.addEventListener("drop", event => {
      if (event.isTrusted) editor.dataset.dropped = "yes"
    })
  })
  await images.last().click()
  await images.last().dragTo(images.first(), {targetPosition: {x: 1, y: 3}})
  await page.waitForFunction(() =>
    document.querySelector('trix-editor[data-dropped="yes"] figcaption')?.textContent === "Cake"
  )
  assert.deepEqual(await captions.allTextContents(), ["Cake", "Tea"])
  await images.first().click()
  const field = page.locator("figcaption textarea:not(.trix-autoresize-clone)")
  await field.fill("Cake & <tea>")
  await field.press("Enter")
  await page.waitForFunction(() => document.querySelector("#body").value.includes("Cake &amp;"))
  await submit(page, 303)
  await ready(page, 2)
  assert.deepEqual(await captions.allTextContents(), ["Cake & <tea>", "Tea"])
  const editor = await page.locator("#body").inputValue()
  await submit(stale, 409)
  const preview = await context.newPage()
  await preview.goto(url+"?preview=1")
  assert.deepEqual(await preview.locator("article figcaption").allTextContents(), ["Cake & <tea>", "Tea"])
  const display = await preview.locator("article").evaluate(article => {
    const copy = article.cloneNode(true)
    for (const img of copy.querySelectorAll("img")) {
      if (!img.getAttribute("src").startsWith("/photos/")) throw Error("unexpected preview")
      img.removeAttribute("src")
    }
    return copy.innerHTML
  })
  const result = await page.evaluate(async () => (await fetch("/detach", {
    method: "POST", headers: {"X-CSRF-Token": document.querySelector("[name=authenticity_token]").value}
  })).status)
  assert.equal(result, 204)
  await submit(page, 409)
  await page.goto(url)
  await ready(page, 1)
  assert.deepEqual(await captions.allTextContents(), ["Tea"])
  await preview.reload()
  assert.deepEqual(await preview.locator("article figcaption").allTextContents(), ["Tea"])
  process.stdout.write(JSON.stringify({editor, display}))
} finally {
  await browser.close()
}
