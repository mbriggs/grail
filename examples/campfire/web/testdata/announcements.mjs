import assert from "node:assert/strict"
import {launchMedia} from "../../testdata/browser.mjs"
import {cableConnection} from "./connection.mjs"
import {post, readers, signedInPage} from "./actions.mjs"

const [url, ada, member] = process.argv.slice(2)
const browser = await launchMedia()
try {
  const {page, other} = await readers(browser, url, ada, member)
  // Keep everything the region ever said, as a screen reader would have read it.
  const listen = tab => tab.evaluate(() => {
    const region = document.getElementById("announcements")
    window.said = []
    new MutationObserver(() => window.said.push(region.innerText.trim())).observe(region, {childList:true})
  })
  const heard = tab => tab.evaluate(() => window.said)
  const wait = (tab, count) => tab.waitForFunction(n => window.said.length >= n, count)
  await listen(page)
  await listen(other)
  assert.equal(await other.locator("#announcements").getAttribute("aria-live"), "polite")

  await post(page, "<div>Tea is <strong>ready</strong></div>")
  await wait(other, 1)
  assert.deepEqual(await heard(other), ["Ada: Tea is ready"])
  assert.deepEqual(await heard(page), [], "read the author's own message back")

  for (let i = 0; i < 5; i++) await post(page, "Burst " + i)
  await wait(other, 2)
  assert.equal((await heard(other)).at(-1), "5 new messages")

  // What a reconnect brings is history.
  await cableConnection(other, "disconnect")
  await post(page, "While away")
  await cableConnection(other, "connect")
  await other.locator("article").filter({hasText:"While away"}).waitFor()
  await post(page, "Back again")
  await wait(other, 3)
  assert.deepEqual((await heard(other)).slice(2), ["Ada: Back again"])

  // Further up, the message isn't on the page. Say so once.
  const reader = await signedInPage(browser, url, member)
  await reader.goto(url + "/rooms/1/@20")
  await reader.waitForSelector("[data-connected]", {state:"attached"})
  await reader.locator("#latest").waitFor()
  await listen(reader)
  await post(page, "Elsewhere 1")
  await wait(reader, 1)
  await post(page, "Elsewhere 2")
  await other.locator("article").filter({hasText:"Elsewhere 2"}).waitFor()
  assert.deepEqual(await heard(reader), ["New messages. Use Jump to latest to read them."])
  await reader.getByRole("link", {name:"Jump to latest"}).press("Enter")
  await reader.locator("article").filter({hasText:"Elsewhere 2"}).waitFor()
  await post(page, "Live again")
  await wait(reader, 2)
  assert.equal((await heard(reader)).at(-1), "Ada: Live again")
} finally {
  await browser.close()
}
