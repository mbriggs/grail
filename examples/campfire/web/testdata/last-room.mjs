import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"
import {openEditor} from "./editor.mjs"
import {post} from "./actions.mjs"

const [url, author, reader] = process.argv.slice(2)
const browser = await launch()
try {
  const sender = await openEditor(browser, url, author)
  const {context, tab} = await openEditor(browser, url, reader)
  const home = url+"/"
  const first = url+"/rooms/1"
  const second = url+"/rooms/2"
  await sender.room(1)
  await tab.goto(home)
  await tab.waitForURL(first)
  await tab.locator("[data-connected]").waitFor({state:"attached"})

  // The room index opens the newest room, even with a previous visit.
  const latest = await context.newPage()
  await latest.goto(url+"/rooms")
  await latest.waitForURL(second)
  await latest.locator("[data-connected]").waitFor({state:"attached"})
  await post(sender.tab,"Arrived in the other tab")
  await tab.getByText("Arrived in the other tab",{exact:true}).waitFor()
  await latest.goto(url+"/searches")
  await latest.getByRole("link",{name:"Exit search"}).click()
  await latest.waitForURL(second)

  // A stale permalink must not become the destination for the next visit.
  await latest.goto(url+"/rooms/999/@1")
  await latest.waitForURL(second)
  await latest.getByRole("alert").filter({hasText:"Room not found"}).waitFor()
  await latest.close()
  await tab.goto(home)
  await tab.waitForURL(second)
  assert.equal(await tab.getByText("Room not found or inaccessible").count(),0)
  await tab.locator('#shared-rooms a[href="/rooms/1"]').click()
  await tab.waitForURL(first)
  const next = await context.newPage()
  await next.goto(home)
  assert.equal(next.url(),first)
} finally {
  await browser.close()
}
