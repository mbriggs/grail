import {cableConnection} from "./connection.mjs"
import {post, readers} from "./actions.mjs"
import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"

// A server that is restarting must not cost anybody the files they picked.
const browser = await launch()
try {
  const [url,ada,member] = process.argv.slice(2)
  const {page,other} = await readers(browser,url,ada,member)
  await other.locator("#files").setInputFiles({name:"unsent.txt",mimeType:"text/plain",buffer:Buffer.from("draft")})
  const picked = other.locator("#picked-files").getByRole("button",{name:"Remove unsent.txt",exact:true})
  await picked.waitFor()
  for (const status of [503,429]) {
    await cableConnection(other,"disconnect")
    await post(page,"While away "+status)
    let refused = 0
    await other.route("**/rooms/1/messages*",route => {
      refused++
      return route.fulfill({status,body:"Try again"})
    },{times:1})
    // It reads the history again by itself.
    await cableConnection(other,"connect")
    await other.locator("article message-content").filter({hasText:"While away "+status}).waitFor({timeout:30000})
    assert.equal(refused,1)
    assert.equal(await picked.count(),1,"lost the picked file after "+status)
  }
  // A longer outage must not turn into a storm of requests, even if the first of the
  // missing pages still arrives.
  await cableConnection(other,"disconnect")
  for (let i=0;i<45;i++) await post(page,"Missed "+i)
  let refused = 0
  let sidebars = 0
  await other.route("**/rooms/1/messages?before=*",route => {
    refused++
    return route.fulfill({status:503,body:"Try again"})
  })
  await other.route("**/users/me/sidebar*",route => {
    sidebars++
    return route.fulfill({status:503,body:"Try again"})
  })
  await other.evaluate(async () => {
    const {cable} = await import("/assets/turbo.min.js")
    ;(await cable.getConsumer()).connect()
  })
  await other.waitForTimeout(12000)
  assert.ok(sidebars >= 1 && sidebars <= 6,sidebars+" sidebars in 12 seconds")
  assert.ok(refused >= 1 && refused <= 6,refused+" reads in 12 seconds")
  assert.equal(await picked.count(),1,"lost the picked file in a longer outage")
  await other.unroute("**/rooms/1/messages?before=*")
  await other.unroute("**/users/me/sidebar*")
  await other.locator("article message-content").getByText("Missed 0",{exact:true}).waitFor({timeout:30000})
  await other.locator("article message-content").getByText("Missed 44",{exact:true}).waitFor()
} finally {
  await browser.close()
}
