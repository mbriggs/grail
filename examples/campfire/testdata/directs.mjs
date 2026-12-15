import assert from "node:assert/strict"
import {base, errors, browser, sharedRoom, signup} from "./browser.mjs"

try {
  const {ada, bea} = await sharedRoom()
  await ada.goto(base + "/account/edit")
  const jason = await signup("Jason & Co", await ada.inputValue("#invite_url"), "jas@example.org")
  await ada.bringToFront()
  await ada.goto(base + "/rooms/directs/new")
  const field = ada.getByRole("combobox", {name: "People"})
  const option = ada.getByRole("option")
  const start = ada.getByRole("button", {name: "Start conversation"})
  await field.fill("Jas")
  await option.filter({hasText: "Jason & Co"}).waitFor()
  await field.press("Enter")
  const removeJason = ada.getByRole("button", {name: "Remove Jason & Co"})
  await removeJason.waitFor()
  await field.fill("a")
  await option.filter({hasText: "Bea"}).waitFor()
  assert.deepEqual(await option.allTextContents(), ["Bea"])
  await option.click()
  await field.press("Backspace")
  await removeJason.click()
  await field.fill("a")
  await option.nth(1).waitFor()
  await field.press("ArrowDown")
  assert.equal(await ada.locator("[aria-selected=true]").textContent(), "Jason & Co")
  await field.press("ArrowUp")
  assert.equal(await ada.locator("[aria-selected=true]").textContent(), "Bea")
  await field.press("Escape")
  await start.click()
  assert.equal(ada.url(), base + "/rooms/directs/new")
  await ada.route("**/autocompletable/users?*", route => route.abort(), {times: 1})
  await field.fill("Missing")
  await ada.getByText(/Search unavailable/).waitFor()
  await start.click()
  assert.equal(ada.url(), base + "/rooms/directs/new")
  await field.fill("Bea")
  await option.click()
  await field.fill("Jas")
  await option.waitFor()
  await field.press("Enter")
  await start.click()
  await ada.waitForURL(base + "/rooms/2")
  for (const viewer of [bea, jason]) {
    await viewer.locator('nav a[href="/rooms/2"]').waitFor()
    assert.equal(viewer.url(), base + "/rooms/1")
  }
  await ada.getByText("Conversation details").click()
  for (const [page, names] of [[ada, ["Bea", "Jason & Co"]], [bea, ["Ada", "Jason & Co"]], [jason, ["Ada", "Bea"]]]) {
    if (page !== ada) await page.goto(base + "/rooms/directs/2/edit")
    assert.deepEqual(await page.locator("section.panel > div").allTextContents(), names)
  }
  await ada.goto(base + "/rooms/directs/new")
  await start.click()
  await ada.waitForURL(base + "/rooms/3")
  await ada.getByText("Conversation details").click()
  await ada.getByText("Ada", {exact: true}).waitFor()
  // The same participants arrive at the same room without JavaScript.
  const plain = await (await browser.newContext({javaScriptEnabled: false, storageState: await ada.context().storageState()})).newPage()
  plain.setDefaultTimeout(5000)
  await plain.goto(base + "/rooms/directs/new")
  assert.equal(await plain.getByRole("combobox").count(), 0)
  await plain.getByText("Choose from the full list instead").click()
  await plain.getByLabel("Bea").check()
  await plain.getByLabel("Jason & Co").check()
  await plain.getByText("Start conversation").click()
  await plain.waitForURL(base + "/rooms/2")
  // Room notification forms work without JavaScript. Shared and direct
  // rooms expose different sets of options, in Campfire's cycling order.
  for (const [id, choices] of [[1, ["mentions", "everything", "nothing", "invisible"]], [2, ["everything", "nothing"]]]) {
    const path = base + "/rooms/" + id + "/involvement"
    await plain.goto(path)
    const select = plain.getByRole("combobox", {name: "Notify me"})
    assert.deepEqual(await select.evaluate(el => Array.from(el.options, o => o.value)), choices)
    for (const value of choices) {
      await select.selectOption(value)
      const [response] = await Promise.all([plain.waitForNavigation(), plain.getByRole("button", {name: "Save changes"}).click()])
      assert.equal(response.status(), 200)
      assert.equal(response.url(), path)
      assert.equal(await select.inputValue(), value)
    }
  }
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
