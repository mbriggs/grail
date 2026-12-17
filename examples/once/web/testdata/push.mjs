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
    await route.fulfill({status:posts.length === 1 ? 503 : posts.length === 4 ? 422 : 200})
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
  await page.goto(url + "/users/me/profile")
  await page.getByLabel("Current password").fill("secret123456")
  await page.getByLabel("New password").fill("a new secret123456")
  assert.equal(posts.length,2)
  const synced = page.waitForResponse(r => r.url() === url + "/users/me/push_subscriptions" && r.request().method() === "POST")
  await page.getByRole("button",{name:"Save profile"}).click()
  assert.equal((await synced).status(),200)
  const rotated = await page.locator("[data-push-session]").getAttribute("data-push-session")
  assert.notEqual(rotated,first)
  await page.waitForFunction(([k,v]) => localStorage.getItem(k) === v, [key,rotated])
  await page.goto(url + "/session")
  assert.equal(await page.locator("[data-push-session]").getAttribute("data-push-session"),rotated)
  assert.equal(posts.length,3)
  assert.equal(await page.evaluate(() => localStorage.getItem("unsubscribed")), null)
  const second = await visit(pat)
  assert.notEqual(rotated,second)
  assert.notEqual(first, second)
  await page.waitForFunction(([k,v]) => localStorage.getItem(k) === v, [key,second])
  assert.equal(await visit(pat), second)
  assert.equal(await page.evaluate(() => localStorage.getItem("unsubscribed")), null)
  assert.equal(posts.length,4)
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
