import assert from "node:assert/strict"
import {launchMedia} from "../../testdata/browser.mjs"
import {messageAction, post, readers} from "./actions.mjs"

const [url, ada, member, axe] = process.argv.slice(2)
const browser = await launchMedia()
const problems = []
async function check(page, state) {
  await page.evaluate(() => Promise.all(document.getAnimations().map(a => a.finished.catch(() => {}))))
  if (!await page.evaluate(() => Boolean(window.axe))) await page.evaluate(await source)
  const found = await page.evaluate(async () => {
    const {violations} = await window.axe.run()
    return violations.flatMap(({id, nodes}) => nodes.map(n => `${id}: ${n.target.join(" ")}: ${n.failureSummary.split("\n").slice(1).join(" ").trim()}`))
  })
  const scheme = await page.evaluate(() => matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light")
  problems.push(...found.map(text => `${state} in ${scheme}: ${text}`))
}
import {readFile} from "node:fs/promises"
// The page's script policy refuses a script tag.
const source = readFile(axe, "utf8")
try {
  const {page, other} = await readers(browser, url, ada, member)
  await post(page, "<div>Plain, with a <a href=\"https://example.com\">link</a></div><pre data-language=\"go\">// total adds up\nfunc total(list []int) int {\n\treturn len(list) + 1 // \"n\"\n}</pre>")
  await post(other, "Mine")
  for (const tab of [page, other]) {
    await tab.locator("article").filter({hasText:"Mine"}).waitFor()
    await check(tab, "room")
    const mine = tab.locator("article").filter({hasText:tab === page ? "Plain" : "Mine"})
    await mine.hover()
    await mine.getByRole("button", {name:"Message options"}).click()
    await check(tab, "message menu")
    await tab.keyboard.press("Escape")
    await messageAction(mine, "New boost").catch(() => mine.getByRole("link", {name:"New boost"}).click())
    await mine.getByRole("combobox").pressSequentially(":")
    await mine.getByRole("option").nth(1).hover()
    await check(tab, "boost menu")
    await mine.getByRole("link", {name:"Cancel"}).click()
    await messageAction(mine, "Edit message")
    await tab.locator(".message__body-content--editing [contenteditable=true]").waitFor()
    await check(tab, "editor")
    await tab.getByRole("link", {name:"Close editor and discard changes"}).click()
    await tab.locator("#composer [contenteditable=true]").pressSequentially("@")
    await tab.locator("#composer .lexxy-prompt-menu__item, .lexxy-prompt-menu [role=option]").nth(1).hover()
    await check(tab, "mentions")
    await tab.keyboard.press("Escape")
  }
  // A message that may not have arrived.
  for (const tab of [page, other]) {
    await tab.route("**/rooms/1/messages*", route => route.request().method() === "POST" ? route.abort() : route.fallback())
    await tab.locator("#composer [contenteditable=true]").pressSequentially(" Unsure")
    await tab.keyboard.press("Enter")
    await tab.locator("#outbox .message--failed").waitFor()
    await check(tab, "unconfirmed message")
    await tab.locator("#outbox").getByRole("button", {name:"Dismiss"}).click()
  }
  for (const path of ["/users/me/profile", "/account/edit", "/rooms/opens/new", "/rooms/opens/1/edit", "/searches?q=Mine", "/users/2"]) {
    for (const tab of [page, other]) {
      if ((await tab.goto(url + path)).status() === 200) await check(tab, path)
    }
  }
  for (const colorScheme of ["light", "dark"]) {
    const guest = await browser.newPage({colorScheme, reducedMotion:"reduce"})
    await guest.goto(url + "/session/new")
    await check(guest, "sign-in")
  }
  assert.equal(problems.length, 0, "\n" + [...new Set(problems)].join("\n"))
} finally {
  await browser.close()
}
