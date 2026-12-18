import assert from "node:assert/strict"
import {readFileSync, writeFileSync} from "node:fs"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const file = "web/templates/catalog/show.html.grail"
const original = readFileSync(file, "utf8")
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage()
  async function edit(title, expected) {
    writeFileSync(file, original.replace("{{ data.Title }}", title))
    const response = await page.goto(process.argv[2])
    assert.equal(response.status(), 200)
    assert.equal(await page.locator("h1").textContent(), expected)
    assert.equal(await page.locator("h1 *").count(), 0)
    assert.equal(await page.locator("main article b").count(), 40)
  }
  await edit("{{ data.Title }}", "A <B>")
  for (let i = 1; i <= 5; i++) {
    await edit(`Catalog ${i}`, `Catalog ${i}`)
    await edit(`${i} {{ data.Title }}`, `${i} A <B>`)
    await edit("{{ data.Missing }}", `${i} A <B>`)
    await edit(`{{ data.Title }} ${i}`, `A <B> ${i}`)
  }
} finally {
  await browser.close()
}
