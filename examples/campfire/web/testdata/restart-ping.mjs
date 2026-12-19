import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"
import {openEditor} from "./editor.mjs"
import {nextPost, post, startPing} from "./actions.mjs"

const [url, ada, david] = process.argv.slice(2)
const browser = await launch()
try {
  const pair = await Promise.all([ada,david].map(token => openEditor(browser,url,token)))
  const [owner, member] = pair.map(person => person.tab)
  const together = async id => {
    // Both people must submit before either sees the other's new sidebar link.
    const ready = Promise.withResolvers()
    let waiting = 0
    for (const page of [owner,member]) {
      await nextPost(page, url+"/rooms/directs", async route => {
        if (++waiting === 2) ready.resolve()
        await ready.promise
        await route.continue()
      })
    }
    await Promise.all([startPing(owner,"David"), startPing(member,"Ada")])
    for (const page of [owner,member]) {
      await page.waitForURL(url+"/rooms/"+id)
      await page.locator('[data-connected][data-room="'+id+'"]').waitFor({state:"attached"})
      await page.locator('#ping-list a[href="/rooms/'+id+'"]').waitFor()
      assert.equal(await page.locator("#ping-list a").count(),1)
    }
  }
  await Promise.all(pair.map(person => person.room(1)))
  await together(2)
  await post(owner,"Before deletion")
  await member.getByText("Before deletion",{exact:true}).waitFor()
  await member.getByRole("link",{name:"Settings for this Ping"}).click()
  member.once("dialog", dialog => dialog.accept())
  await member.getByRole("button",{name:"Delete Ping"}).click()
  for (const page of [owner,member]) {
    await page.waitForURL(url+"/rooms/1")
    await page.locator('[data-connected][data-room="1"]').waitFor({state:"attached"})
    await page.locator('#shared-rooms a[href="/rooms/1"]').waitFor()
    assert.equal(await page.locator("#ping-list a").count(),0)
  }

  // The old rows still exist. The cleanup worker runs after both tabs close.
  await together(3)
  for (const page of [owner,member]) {
    assert.equal(await page.getByText("Before deletion",{exact:true}).count(),0)
  }
  await post(member,"Fresh conversation")
  await owner.getByText("Fresh conversation",{exact:true}).waitFor()
} finally {
  await browser.close()
}
