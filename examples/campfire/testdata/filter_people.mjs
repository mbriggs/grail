import assert from "node:assert/strict"
import {base, browser} from "./browser.mjs"

try {
  const page = await browser.newPage()
  page.setDefaultTimeout(6000)
  await page.goto(base + "/session/new")
  await page.getByLabel("Email address").fill("ada@example.org")
  await page.getByLabel("Password").fill("secret123456")
  await page.getByRole("button", {name: "Sign in"}).click()
  await page.waitForURL(base + "/rooms/1")
  await page.goto(base + "/rooms/closeds/new")
  const search = page.getByRole("searchbox")
  const names = page.locator("fieldset label:visible")
  const visible = async () => (await names.allTextContents()).map(name => name.trim())
  assert.equal(await names.count(), 21)
  assert.equal(await page.getByRole("checkbox", {name: "Ada"}).count(), 0)
  for (const [text, expected] of [
    ["mary", ["Mary Ann Lee", "Mary Brown"]],
    ["MARY ann", ["Mary Ann Lee"]],
    ["o'brien", ["Sean O'Brien"]],
    ["dr.", ["Dr. Who"]],
    ["3d", ["3D Studio"]],
    ['"the rock"', ['Dwayne "The Rock" Johnson']],
    ["[]", []],
  ]) {
    await search.fill(text)
    assert.deepEqual(await visible(), expected)
    if (expected.length === 1 && ["o'brien", "MARY ann"].includes(text)) await page.getByLabel(expected[0]).check()
  }
  await search.press("Enter")
  assert.equal(new URL(page.url()).pathname, "/rooms/closeds/new")
  await page.getByLabel("Room name").fill("Planning")
  await page.getByRole("button", {name: "Create room"}).click()
  await page.waitForURL(base + "/rooms/2")
  await page.getByText("Edit room").click()
  assert.deepEqual((await visible()).slice(0, 4), ["Ada", "Mary Ann Lee", "Sean O'Brien", "3D Studio"])
  assert.equal(await page.locator("fieldset :checked").count(), 3)
  await search.fill("sean")
  await page.getByLabel("Sean O'Brien").uncheck()
  await search.fill("")
  assert.equal(await names.count(), 21)
  await page.getByRole("button", {name: "Save changes"}).click()
  await page.waitForURL(base + "/rooms/2")
  await page.getByText("Edit room").click()
  assert.deepEqual(await page.locator("fieldset :checked").evaluateAll(items => items.map(i => i.labels[0].textContent.trim())), ["Ada", "Mary Ann Lee"])

  // Compare Rails' blank multiple-select fallback with a separate presence
  // marker on a copy. Neither should be added to the actual membership form.
  const form = page.locator("form").filter({has: page.locator("fieldset")})
  const entries = () => form.evaluate(node => {
    const copy = node.cloneNode(true)
    const marker = document.createElement("input")
    marker.type = "hidden"
    marker.name = "user_ids_present"
    marker.value = "1"
    copy.prepend(marker)
    const marked = new FormData(copy)
    marker.name = "user_ids[]"
    marker.value = ""
    return [new FormData(node).getAll("user_ids[]"), marked.getAll("user_ids[]"), marked.get("user_ids_present"), new FormData(copy).getAll("user_ids[]")]
  })
  assert.deepEqual(await entries(), [["1", "2"], ["1", "2"], "1", ["", "1", "2"]])
  for (const name of ["Ada", "Mary Ann Lee"]) await form.getByRole("checkbox", {name, exact: true}).uncheck()
  assert.deepEqual(await entries(), [[], [], "1", [""]])
  const [rejected] = await Promise.all([page.waitForNavigation(), form.getByRole("button", {name: "Save changes"}).click()])
  assert.equal(rejected.status(), 422)
  assert.equal(await form.locator(":checked").count(), 0)
  await page.goto(base + "/rooms/closeds/2/edit")
  assert.deepEqual((await entries())[0], ["1", "2"])
} finally {
  await browser.close()
}
