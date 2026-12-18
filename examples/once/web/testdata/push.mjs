import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, ada, pat] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage({permissions:["notifications"],userAgent:"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36"})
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
    if (route.request().method() !== "POST") return route.continue()
    posts.push(route.request())
    if (posts.length === 1) return route.fulfill({status:503})
    await route.continue()
  })
  async function device() {
    await page.goto(url+"/users/me/push_subscriptions")
    const devices = page.locator("#push_subscriptions li")
    assert.equal(await devices.count(),1)
    assert.equal(await devices.locator(".endpoint").textContent(),"https://web.push.apple.com/abc")
    return devices.locator("form").filter({hasText:"Delete subscription"}).getAttribute("action")
  }
  async function signOut() {
    await page.getByRole("button",{name:"Log out"}).click()
    await page.waitForURL("**/session/new*")
    assert.equal(await page.evaluate(() => localStorage.getItem("unsubscribed")), "yes")
  }
  async function visit(value) {
    await page.context().addCookies([{url, name:"session_token", value}])
    await page.goto(url + "/users/me/profile")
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
  const initialDevice = await device()
  const panel = page.locator("#push_subscriptions")
  assert.equal(await panel.locator("strong").textContent(),"Chrome 130.0.0.0 on macOS")
  const back = page.getByRole("link",{name:"Back",exact:true})
  assert.equal(await back.getAttribute("href"),"/rooms/1")
  for (const [width,height] of [[1280,844],[375,720]]) {
    await page.setViewportSize({width,height})
    await page.emulateMedia({colorScheme:width===375 ? "dark" : "light"})
    await page.evaluate(async () => {
      await document.fonts.ready
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
    })
    const arrow = await back.boundingBox()
    assert.ok(Math.abs(arrow.width-arrow.height) < 1)
    if (process.env.ONCE_CAPTURE) await page.screenshot({animations:"disabled",path:process.env.ONCE_CAPTURE+"devices-"+width+".png"})
    const endpoint = panel.locator(".endpoint")
    const original = await endpoint.textContent()
    await endpoint.evaluate(el => el.textContent += "x".repeat(240))
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth),width)
    for (const name of ["Send test notification","Delete subscription"]) {
      const button = panel.getByRole("button",{name})
      await button.focus()
      assert.ok(await button.evaluate(el => el === document.activeElement))
      const box = await button.boundingBox()
      assert.ok(box.width >= 32 && box.x+box.width <= width)
      await button.blur()
    }
    await endpoint.evaluate((el,text) => el.textContent = text,original)
  }
  await back.click()
  await page.waitForURL(url+"/rooms/1")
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
  assert.notEqual(await device(),initialDevice)
  await page.goto(url + "/users/me/profile")
  assert.equal(await page.locator("[data-push-session]").getAttribute("data-push-session"),rotated)
  assert.equal(posts.length,3)
  assert.equal(await page.evaluate(() => localStorage.getItem("unsubscribed")), null)
  await signOut()
  await page.evaluate(() => localStorage.removeItem("unsubscribed"))
  const refused = page.waitForResponse(r => r.url() === url + "/users/me/push_subscriptions" && r.request().method() === "POST")
  const second = await visit(pat)
  assert.equal((await refused).status(),422)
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
  await signOut()
} finally {
  await browser.close()
}
