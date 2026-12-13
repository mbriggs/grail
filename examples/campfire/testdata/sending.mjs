import assert from "node:assert/strict"
import {base, browser, errors, signup} from "./browser.mjs"

try {
  const author = "J$Z$ $constructor$"
  const page = await signup(author, base + "/first_run", "author@example.org")
  const editor = page.locator(".compose .editable")
  const submit = page.getByText("Send", {exact: true})
  const outbox = page.locator("#outbox article")
  const messages = "**/rooms/1/messages"
  const text = "sed 's/a/$&/' and echo $'b' and $$ and $\x60 and $messageTimestamp$ <strong>literal</strong>"
  const hold = Promise.withResolvers()
  let posts = 0
  await page.route(messages, async route => {
    if (++posts === 1) await hold.promise
    await route.continue()
  })
  await editor.fill(text)
  await submit.click()
  await outbox.waitFor()
  assert.equal(await outbox.locator("strong").innerText(), author)
  assert.equal(await outbox.locator("p").textContent(), text)
  await editor.fill("Next one")
  await submit.click()
  await editor.fill("Still writing")
  assert.equal(await outbox.count(), 2)
  assert.equal(posts, 1)
  hold.resolve()
  await page.locator("#message-2").waitFor()
  await outbox.first().waitFor({state: "detached"})
  assert.deepEqual(await page.locator("#timeline article .prose").allInnerTexts(), [text, "Next one"])
  assert.equal(await editor.innerText(), "Still writing")
  assert.equal(posts, 2)
  await page.unroute(messages)

  // The response can be lost after the database commits.
  await page.route(messages, async route => {
    const response = await route.fetch()
    assert.equal(response.status(), 200)
    await route.abort()
  }, {times: 1})
  await submit.click()
  await page.locator("#message-3").waitFor()
  await outbox.getByText(/Check the room/).waitFor()
  assert.equal(await outbox.locator("p").textContent(), "Still writing")
  await outbox.getByText("Dismiss").click()

  await page.route(messages, route => route.fulfill({status: 422, body: "Invalid file"}), {times: 1})
  await editor.fill(text)
  const file = page.locator('.compose input[type=file]')
  await file.setInputFiles({name: "note.txt", mimeType: "text/plain", buffer: Buffer.from("test")})
  await submit.click()
  await outbox.getByText(/Invalid file/).waitFor()
  await editor.fill("Newer draft")
  await outbox.getByText("Restore").click()
  assert.equal(await editor.innerText(), "Newer draft")
  await editor.fill("")
  await outbox.getByText("Restore").click()
  assert.equal(await editor.innerText(), text)
  assert.equal(await file.evaluate(input => input.files[0].name), "note.txt")
  assert.equal(await outbox.count(), 0)
  assert.equal(await page.locator("#timeline article").count(), 3)
  await page.route(messages, route => route.fulfill({status: 404}), {times: 1})
  await submit.click()
  await outbox.getByText(/room is unavailable/).waitFor()
  assert.equal(await outbox.locator("p").textContent(), text)
  assert.equal(await page.locator(".compose").evaluate(form => form.inert), true)
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
