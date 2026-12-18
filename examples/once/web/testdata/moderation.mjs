import {cableConnection} from "./connection.mjs"
import {messageAction, post, readers, replace} from "./actions.mjs"
import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
async function checkProfile(page, button, state) {
  await button.waitFor()
  const active = state === "active"
  assert.equal(await page.locator("section.panel fieldset").count(), Number(active))
  const message = page.getByRole("button",{name:"Message Grace"})
  assert.equal(await message.count(), Number(active))
  assert.equal(await page.getByLabel("Share to get them back into their account").count(), Number(active))
  // Once uses the full panel for moderation and insets the message button by 3ch per side.
  for (const [width,height] of [[1280,844],[375,720]]) {
    await page.setViewportSize({width,height})
    await page.emulateMedia({colorScheme:width === 375 ? "dark" : "light"})
    await page.evaluate(async () => {
      await document.fonts.ready
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
    })
    if (process.env.ONCE_CAPTURE) await page.screenshot({animations:"disabled",path:process.env.ONCE_CAPTURE+state+"-"+width+".png"})
    const box = await button.boundingBox()
    const panel = await page.locator("section.panel > .flex").boundingBox()
    assert.ok(Math.abs(box.width-panel.width) < 2, JSON.stringify(box))
    assert.ok(box.x >= 0 && box.x+box.width <= width)
    if (active) {
      const direct = await message.boundingBox()
      assert.ok(direct.x > box.x && direct.width > box.width * 0.75)
      assert.ok(Math.abs(direct.x*2 + direct.width - width) < 2)
    }
  }
}
try {
  const [url, ada, member, jobs] = process.argv.slice(2)
  const {page,other} = await readers(browser,url,ada,member)
  const context = page.context()
  // One reader sees the removals live. The sleeping tab must recover
  // from history even though it missed both deletion broadcasts.
  const sleeping = await context.newPage()
  await sleeping.goto(page.url())
  await sleeping.waitForSelector("[data-connected]",{state:"attached"})
  await post(page, "Still here")
  await post(other, "Spam one")
  await post(other, "Spam two")
  for (const reader of [page,sleeping]) await reader.getByText("Spam two").waitFor()
  const removed = sleeping.locator("article").filter({hasText:"Spam one"})
  const removedID = await removed.getAttribute("id")
  await messageAction(removed, "Edit message")
  const removedEditor = sleeping.locator("#"+removedID+" [contenteditable=true]")
  await removedEditor.filter({hasText:"Spam one"}).waitFor()
  await replace(removedEditor, "Unsent moderation edit")
  await cableConnection(sleeping, "disconnect")
  const admin = await context.newPage()
  await admin.goto(new URL("/account/users",page.url()).href)
  await admin.getByRole("link",{name:"Grace"}).click()
  const ban = admin.getByRole("button",{name:"Ban Grace"})
  await checkProfile(admin, ban, "active")
  admin.once("dialog",d=>d.dismiss())
  await ban.click()
  await ban.waitFor()
  admin.once("dialog",d=>d.accept())
  await ban.click()
  const undo = admin.getByRole("button",{name:"Remove ban"})
  await checkProfile(admin, undo, "banned")
  await admin.setViewportSize({width:1280,height:844})
  await other.locator("[data-connected]").waitFor({state:"detached"})
  assert.ok((await context.request.post(jobs+"/moderation")).ok())
  await page.getByText("Spam two").waitFor({state:"detached"})
  assert.ok(await sleeping.getByText("Spam two").isVisible())
  assert.equal(await removedEditor.textContent(),"Unsent moderation edit")
  await cableConnection(sleeping, "connect")
  assert.equal(await sleeping.locator("#"+removedID).count(),0)
  for (const reader of [page,sleeping]) {
    assert.equal(await reader.getByText(/^Spam (one|two)$/).count(),0)
    await reader.getByText("Still here").waitFor()
  }
  admin.once("dialog",d=>d.accept())
  await undo.click()
  await ban.waitFor()
  await other.reload()
  await other.waitForURL("**/session/new*")
  await admin.goto(new URL("/account/edit",page.url()).href)
  const promote = admin.getByRole("button",{name:"Make Grace an administrator"})
  await promote.click()
  await admin.getByRole("button",{name:"Make Grace a member"}).click()
  await promote.waitFor()
  admin.once("dialog",d=>d.accept())
  await admin.getByRole("button",{name:"Remove Grace"}).click()
  await admin.getByRole("link",{name:"Grace"}).waitFor({state:"detached"})
  assert.ok((await context.request.post(jobs+"/directory")).ok())
  await admin.goto(new URL("/account/edit",page.url()).href)
  for (const [last,next] of [["0500","0501"],["1000","1001"]]) {
    const link = name => admin.getByRole("link",{name:"Visitor "+name})
    assert.equal(await link(next).count(),0)
    await link(last).scrollIntoViewIfNeeded()
    await link(next).waitFor()
  }
  assert.equal(await admin.getByRole("link",{name:"My settings"}).count(),1)
  const profiles = await admin.locator('a[href^="/users/"]:not([href="/users/me/profile"])').evaluateAll(links => links.map(a => a.href))
  assert.equal(profiles.length,1002)
  assert.equal(new Set(profiles).size,1002)
  assert.ok(profiles.every(profile=>/^\/users\/\d+$/.test(new URL(profile).pathname)))
  assert.equal(await admin.locator("li img[loading=lazy]").count(),1002)
  assert.equal(await admin.getByRole("heading",{name:"Members"}).count(),1)
  await admin.getByRole("link",{name:"Visitor 1001"}).click()
  await admin.getByRole("button",{name:"Ban Visitor 1001"}).waitFor()

  const back = page => page.getByRole("link",{name:"Back",exact:true})
  assert.equal(await back(admin).getAttribute("href"),"/account/edit")

  const plain = await browser.newPage({javaScriptEnabled:false,storageState:await context.storageState()})
  await plain.goto(new URL("/account/edit",page.url()).href)
  const promoteFirst = plain.getByRole("button",{name:"Make Visitor 0001 an administrator"})
  await promoteFirst.click()
  await plain.getByRole("button",{name:"Make Visitor 0001 a member"}).click()
  await promoteFirst.waitFor()
  await plain.getByRole("link",{name:"Next page"}).click()
  await plain.waitForURL("**/account/users?page=2")
  await plain.getByRole("link",{name:"Visitor 0501"}).waitFor()
  assert.equal(await plain.getByRole("heading",{name:"Administrators"}).count(),0)
  await plain.getByRole("link",{name:"Visitor 0501"}).click()
  await back(plain).click()
  await plain.waitForURL("**/account/users?page=2")
  await plain.getByRole("link",{name:"Visitor 0501"}).waitFor()
} finally {
  await browser.close()
}
