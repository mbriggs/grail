import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"
import {signedInPage} from "./actions.mjs"

const [url, owner, successor] = process.argv.slice(2)
const browser = await launch()
try {
  const ada = await signedInPage(browser, url, owner)
  const grace = await signedInPage(browser, url, successor)
  const edit = url + "/account/edit"
  const controls = page => page.getByLabel("Account name", {exact:true})
  const role = (page, name) => page.getByRole("button", {name:"Make " + name + " a member"})
  await ada.goto(edit)
  await grace.goto(edit)
  assert.equal(await controls(grace).count(), 0)
  await ada.getByRole("button", {name:"Make Grace an administrator"}).click()
  await role(ada, "Grace").waitFor()
  await grace.reload()
  await controls(grace).waitFor()
  await role(grace, "Ada").click()
  await grace.getByRole("button", {name:"Make Ada an administrator"}).waitFor()

  // Ada still has the page that offered to demote Grace. Only Grace
  // should have administrative controls after the handoff.
  const reply = ada.waitForResponse(r => r.url() === url + "/account/users/2" && r.request().method() === "POST")
  await role(ada, "Grace").click()
  assert.equal((await reply).status(), 403)
  await ada.goto(edit)
  assert.equal(await controls(ada).count(), 0)
  await ada.locator("#people_1").getByRole("link", {name:"Grace", exact:true}).waitFor()
  assert.equal(await ada.locator("#people_1 form").count(), 0)

  await controls(grace).fill("New team")
  await grace.getByRole("button", {name:"Save name"}).click()
  await grace.reload()
  assert.equal(await controls(grace).inputValue(), "New team")
  await ada.reload()
  assert.equal(await ada.locator("h1").textContent(), "New team")
  await ada.goto(url + "/rooms/1")
  await ada.locator("[data-connected]").waitFor({state:"attached"})
} finally {
  await browser.close()
}
