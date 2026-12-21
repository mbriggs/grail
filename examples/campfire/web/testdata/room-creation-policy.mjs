import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"
import {signedInPage, startPing, toggleSetting} from "./actions.mjs"

const [url, admin, member] = process.argv.slice(2)
const browser = await launch()
try {
  const settings = await signedInPage(browser, url, admin)
  await settings.goto(url + "/account/edit")
  const restriction = settings.getByRole("checkbox", {name:"Must be admin to create new rooms"})
  const restrict = async enabled => {
    await toggleSetting(restriction)
    assert.equal(await restriction.isChecked(), enabled)
  }

  const draft = await signedInPage(browser, url, member)
  const home = url + "/rooms/1"
  const create = page => page.getByRole("link", {name:"New Chat Room"})
  await draft.goto(home)
  await create(draft).click()
  await draft.getByLabel("Room name").fill("Design")
  await restrict(true)
  const save = draft.waitForResponse(r => r.url() === url + "/rooms/opens" && r.request().method() === "POST")
  await draft.getByRole("button", {name:"Save room"}).click()
  assert.equal((await save).status(), 403)

  // Chromium can still be navigating to its error page after the empty 403.
  // Continue in a new tab with the same member cookies.
  const context = draft.context()
  await draft.close()
  for (const kind of ["opens", "closeds"]) {
    const path = url + "/rooms/" + kind + "/new"
    assert.equal((await context.request.get(path)).status(), 403)
    assert.equal((await settings.context().request.get(path)).status(), 200)
  }
  const room = await context.newPage()
  await room.goto(home)
  await room.locator('#shared-rooms a[href="/rooms/2"]').waitFor({state:"attached"})
  assert.equal(await create(room).count(), 0)
  assert.equal(await room.locator("#shared-rooms a").count(), 2)

  // The same membership can still start a private conversation.
  await startPing(room, "Ada")
  await room.getByRole("heading", {name:"Ping with Ada", exact:true}).waitFor()
  await restrict(false)
  await room.goto(home)
  await create(room).click()
  await room.getByLabel("Room name").fill("Design")
  await room.getByRole("button", {name:"Save room"}).click()
  await room.getByRole("heading", {name:"Design", exact:true}).waitFor()
} finally {
  await browser.close()
}
