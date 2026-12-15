import assert from "node:assert/strict"
import {base, errors, browser, sharedRoom} from "./browser.mjs"

try {
  const {ada, bea} = await sharedRoom()
  const editor = ada.locator(".compose .editable")
  await editor.fill("Morning")
  await editor.press("Enter")
  const a = ada.locator("#message-1")
  const b = bea.locator("#message-1")
  await b.waitFor()
  await a.locator("summary").click()
  await a.getByRole("button", {name: "New boost"}).click()
  const draft = a.getByRole("textbox", {name: "Boost"})
  await draft.fill("Hey!")
  await draft.press("ArrowLeft")

  await b.locator("summary").click()
  await b.locator(".quick-boosts").waitFor()
  assert.deepEqual(await b.locator(".quick-boosts button").evaluateAll(nodes =>
    nodes.map(el => [el.textContent, el.ariaLabel])), [
    ["👍", "Thumbs up"], ["👏", "Clapping"], ["👋", "Waving hand"], ["💪", "Muscle"],
    ["❤️", "Red heart"], ["😂", "Face with tears of joy"], ["🎉", "Party popper"], ["🔥", "Fire"]
  ])
  await b.getByRole("button", {name: "Thumbs up"}).click()
  await a.locator(".boost.emoji-only span").filter({hasText: "👍"}).waitFor()
  assert.equal(await draft.inputValue(), "Hey!")
  assert.equal(await draft.evaluate(el => el.selectionStart), 3)
  assert.equal(await a.locator(".boost button").count(), 0)

  // An edit and a new boost can both replace the entire message.
  await ada.evaluate(async () => {
    const body = new URLSearchParams({
      authenticity_token: document.querySelector(".compose [name=authenticity_token]").value,
      _method: "PATCH", "message[body]": "Updated"
    })
    await fetch("/rooms/1/messages/1", {method: "POST", body, redirect: "manual"})
  })
  await a.getByText("Updated").waitFor()
  assert.equal(await draft.inputValue(), "Hey!")
  await ada.evaluate(() => refresh())
  assert.equal(await draft.inputValue(), "Hey!")
  assert.equal(await draft.evaluate(el => el === document.activeElement), true)
  await draft.press("Enter")
  await b.locator(".boost").getByText("Hey!").waitFor()
  await draft.waitFor({state: "detached"})
  await bea.reload()
  await b.locator(".boost").getByText("Hey!").waitFor()
  const boost = b.locator(".boost.emoji-only").filter({hasText: "👍"})
  await boost.getByRole("button", {name: "👍"}).click()
  const url = base + "/rooms/1/messages/1/boosts/" + await boost.getAttribute("data-id")
  const [response] = await Promise.all([
    bea.waitForResponse(url),
    boost.getByRole("button", {name: "Delete this boost", exact: true}).click()
  ])
  assert.equal(response.status(), 204)
  assert.equal(response.request().method(), "POST")
  const fields = new URLSearchParams(response.request().postData())
  assert.deepEqual(fields.getAll("_method"), ["DELETE"])
  const token = await bea.locator('head meta[name="csrf-token"]').getAttribute("content")
  assert.ok(token)
  assert.equal(await response.request().headerValue("x-csrf-token"), token)
  assert.equal(fields.has("authenticity_token"), false)
  assert.equal(await b.locator('[name="authenticity_token"], meta').count(), 0)
  await a.locator(".boost").getByText("👍").waitFor({state: "detached"})
  await ada.goto(base + "/rooms/1/@1")
  assert.deepEqual(await a.locator(".boost strong").allTextContents(), ["Ada"])
  assert.equal(await a.locator(".boost").getByText("Hey!").count(), 1)
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
