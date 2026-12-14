import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const base = process.argv[2]
  const context = await browser.newContext()
  context.setDefaultTimeout(5000)
  const original = await context.newPage()
  await original.goto(base + "/edit")
  const other = await context.newPage()
  // Serve a different site entirely inside Chrome, without external traffic.
  const external = "http://localhost:7777/mail"
  await other.route(external, route => route.fulfill({
    contentType: "text/html",
    body: `<a href="${base}/join">Invitation</a>
      <form method="post" action="${base}/edit"><button>Save</button></form>`
  }))
  async function submit(page) {
    const response = page.waitForResponse(r => r.request().method() === "POST")
    await page.click("button")
    return (await response).status()
  }
  await other.goto(external)
  assert.equal(await submit(other), 403)
  await other.goto(external)
  const link = other.waitForResponse(base + "/join")
  await other.click("a")
  const response = await link
  assert.equal(response.status(), 200)
  assert.equal(await response.headerValue("x-observed-site"), "cross-site")
  assert.equal(await submit(original), 201)
} finally {
  await browser.close()
}
