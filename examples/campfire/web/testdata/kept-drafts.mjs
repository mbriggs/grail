import assert from "node:assert/strict"
import {launchMedia} from "../../testdata/browser.mjs"
import {nextPost, post, signedInPage} from "./actions.mjs"

// The server restarts, the connection drops, or the answer is an error. Each time the form
// stays as it was typed, and a second try saves it.
const [url, ada] = process.argv.slice(2)
const browser = await launchMedia()
try {
  const page = await signedInPage(browser, url, ada)
  const failures = {
    offline: route => route.abort("connectionfailed"),
    restarting: route => route.fulfill({status:503, contentType:"text/html", body:"<h1>Restarting</h1>"})
  }
  const forms = [
    {path:"/users/me/profile", label:"Bio", save:"Save profile"},
    {path:"/account/edit", label:"Account name", save:"Save name"},
    {path:"/rooms/opens/1/edit", label:"Room name", save:"Save room"}
  ]
  for (const {path, label, save} of forms) {
    for (const [name, fail] of Object.entries(failures)) {
      await page.goto(url + path)
      const field = page.getByLabel(label, {exact:true})
      const draft = "Typed while " + name
      await field.fill(draft)
      await nextPost(page, "**/*", fail)
      await page.getByRole("button", {name:save}).click()
      await page.getByRole("alert").filter({hasText:"Could not confirm that this was saved."}).waitFor()
      assert.equal(new URL(page.url()).pathname, path, name)
      assert.equal(await field.inputValue(), draft, path + " " + name)
      const loaded = page.waitForEvent("load")
      const answer = page.waitForResponse(response => response.request().method() === "POST")
      await page.getByRole("button", {name:save}).click()
      assert.ok((await answer).status() < 400, path)
      await loaded
      if (path.startsWith("/rooms/")) {
        // The room has a layout of its own. None of the form's styles may follow.
        await page.locator("[data-connected]").waitFor({state:"attached"})
        assert.deepEqual(await page.evaluate(() => [...document.styleSheets].map(sheet => sheet.href).filter(href => /_reset|layout\.css/.test(href))), [])
      }
      await page.getByRole("alert").filter({hasText:"Could not confirm"}).waitFor({state:"detached"})
      await page.goto(url + path)
      assert.equal(await page.getByLabel(label, {exact:true}).inputValue(), draft, path + " was not saved")
    }
  }

  // The message editor on a page of its own.
  await page.goto(url + "/rooms/1")
  await page.waitForSelector("[data-connected]", {state:"attached"})
  await post(page, "As sent")
  const id = await page.locator("article").filter({hasText:"As sent"}).getAttribute("data-message-id")
  await page.goto(url + "/rooms/1/messages/" + id + "/edit")
  const editor = page.locator("lexxy-editor [contenteditable=true]")
  await editor.fill("As edited")
  for (const fail of Object.values(failures)) {
    await nextPost(page, "**/*", fail)
    await page.getByRole("button", {name:"Save changes"}).click()
    await page.getByRole("alert").filter({hasText:"Could not confirm that this was saved."}).waitFor()
    assert.equal(await editor.innerText(), "As edited")
  }
  await page.getByRole("button", {name:"Save changes"}).click()
  await page.waitForURL("**/messages/" + id)
  await page.getByText("As edited").waitFor()

  // After a save, the page's other buttons still work.
  await page.goto(url + "/users/me/profile")
  await page.getByRole("button", {name:"Save profile"}).click()
  await page.getByRole("status").filter({hasText:"✓"}).waitFor()
  await page.locator("[data-qr]").first().click()
  await page.getByRole("dialog").getByRole("button", {name:"Close"}).click()
  await page.evaluate(() => {
    Object.defineProperty(navigator, "serviceWorker", {configurable:true, value:{getRegistration:async () => ({pushManager:{getSubscription:async () => ({endpoint:"https://push.example/1", unsubscribe:async () => {}})}})}})
  })
  const leaving = page.waitForRequest(request => request.method() === "POST")
  await nextPost(page, "**/*", route => route.abort())
  await page.getByRole("button", {name:"Log out"}).click()
  assert.match((await leaving).postData(), /push\.example/)

  // A limit answers without a page.
  await page.goto(url + "/account/edit")
  await page.getByLabel("Account name").fill("Limited")
  await nextPost(page, "**/*", route => route.fulfill({status:429, body:""}))
  await page.getByRole("button", {name:"Save name"}).click()
  await page.getByRole("alert").filter({hasText:"Wait a few minutes"}).waitFor()
  assert.equal(await page.getByLabel("Account name").inputValue(), "Limited")
  assert.ok(await page.getByRole("button", {name:"Save name"}).evaluate(button => document.activeElement === button) || browser.browserType().name() === "webkit")

  // Typing stops while an answer is on its way, so none of it can be lost.
  await page.goto(url + "/account/edit")
  const answer = Promise.withResolvers()
  await nextPost(page, "**/*", async route => { await answer.promise; await route.fallback() })
  const name = page.getByLabel("Account name")
  await name.fill("é".repeat(101))
  await name.press("Enter")
  await page.locator("form[data-keep-draft][inert]").waitFor({state:"attached"})
  await page.keyboard.type("more")
  answer.resolve()
  await page.getByRole("alert").filter({hasText:"account name of up to 200 bytes"}).waitFor()
  assert.equal(await name.inputValue(), "é".repeat(101))
  assert.ok(await name.evaluate(field => document.activeElement === field))

  // The server refuses a name, and the page keeps it.
  await page.goto(url + "/account/edit")
  await page.getByLabel("Account name").fill("é".repeat(101))
  await page.getByRole("button", {name:"Save name"}).click()
  await page.getByRole("alert").filter({hasText:"account name of up to 200 bytes"}).waitFor()
  assert.equal(await page.getByLabel("Account name").inputValue(), "é".repeat(101))
} finally {
  await browser.close()
}
