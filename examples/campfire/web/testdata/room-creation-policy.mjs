import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"
import {signedInPage} from "./actions.mjs"

const [url, admin, member] = process.argv.slice(2)
const browser = await launch()
try {
  const settings = await signedInPage(browser, url, admin)
  await settings.goto(url + "/account/edit")
  const restriction = settings.getByRole("checkbox", {name:"Must be admin to create new rooms"})
  const restrict = async enabled => {
    const previous = await restriction.elementHandle()
    await restriction.press("Space")
    await settings.waitForFunction(node => !node.isConnected, previous)
    assert.equal(await restriction.isChecked(), enabled)
  }

  const draft = await signedInPage(browser, url, member)
  const home = url + "/rooms/1"
  const create = draft.getByRole("link", {name:"New Chat Room"})
  await draft.goto(home)
  await create.click()
  await draft.getByLabel("Room name").fill("Design")
  await restrict(true)
  const save = draft.waitForResponse(r => r.url() === url + "/rooms/opens" && r.request().method() === "POST")
  await draft.getByRole("button", {name:"Save room"}).click()
  assert.equal((await save).status(), 403)

  for (const kind of ["opens", "closeds"]) {
    const path = url + "/rooms/" + kind + "/new"
    assert.equal((await draft.context().request.get(path)).status(), 403)
    assert.equal((await settings.context().request.get(path)).status(), 200)
  }
  await draft.goto(home)
  await draft.locator('#shared-rooms a[href="/rooms/2"]').waitFor({state:"attached"})
  assert.equal(await create.count(), 0)
  assert.equal(await draft.locator("#shared-rooms a").count(), 2)

  // The same membership can still start a private conversation.
  await draft.getByRole("link", {name:"New Ping"}).click()
  await draft.getByRole("combobox").fill("Ada")
  await draft.getByRole("option", {name:"Ada"}).click()
  await draft.getByRole("button", {name:"Start Ping"}).click()
  await draft.getByRole("heading", {name:"Ping with Ada", exact:true}).waitFor()
  await restrict(false)
  await draft.goto(home)
  await create.click()
  await draft.getByLabel("Room name").fill("Design")
  await draft.getByRole("button", {name:"Save room"}).click()
  await draft.getByRole("heading", {name:"Design", exact:true}).waitFor()
} finally {
  await browser.close()
}
