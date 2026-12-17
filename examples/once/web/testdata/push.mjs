import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, ada, pat] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage({permissions:["notifications"]})
  page.setDefaultTimeout(5000)
  await page.addInitScript(() => {
    const subscription = {
      endpoint: "https://web.push.apple.com/abc",
      toJSON() { return {endpoint:this.endpoint, keys:{p256dh:"abc", auth:"xyz"}} },
      async unsubscribe() { localStorage.setItem("unsubscribed", "yes") }
    }
    navigator.serviceWorker.getRegistration = async () => ({pushManager:{getSubscription:async () => subscription}})
  })
  const posts = []
  await page.route("**/users/me/push_subscriptions", async route => {
    posts.push(route.request())
    await route.fulfill({status:posts.length === 1 ? 503 : posts.length === 3 ? 422 : 200})
  })
  async function visit(value) {
    await page.context().addCookies([{url, name:"session_token", value}])
    await page.goto(url + "/session")
    const marker = await page.locator("[data-push-session]").getAttribute("data-push-session")
    assert.match(marker, /^[0-9a-f]{64}$/)
    assert.ok(!(await page.content()).includes(value))
    return marker
  }
  const key = "push-subscription-synced-session"
  const failed = page.waitForResponse(r => r.status() === 503)
  const first = await visit(ada)
  await failed
  assert.equal(await page.evaluate(k => localStorage.getItem(k), key), null)
  assert.equal(await visit(ada), first)
  await page.waitForFunction(k => !!localStorage.getItem(k), key)
  assert.equal(await visit(ada), first)
  const second = await visit(pat)
  assert.notEqual(first, second)
  await page.waitForFunction(([k,v]) => localStorage.getItem(k) === v, [key,second])
  assert.equal(await visit(pat), second)
  assert.equal(await page.evaluate(() => localStorage.getItem("unsubscribed")), null)
  assert.equal(posts.length,3)
  for (const post of posts) {
    assert.ok(post.headers()["x-csrf-token"])
    assert.deepEqual(post.postDataJSON(),{push_subscription:{endpoint:"https://web.push.apple.com/abc",p256dh_key:"abc",auth_key:"xyz"}})
  }
  await page.getByRole("button",{name:"Sign out"}).click()
  await page.waitForURL("**/session/new*")
  assert.equal(await page.evaluate(() => localStorage.getItem("unsubscribed")), "yes")
} finally {
  await browser.close()
}
