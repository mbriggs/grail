import assert from "node:assert/strict"
import {createRequire} from "node:module"
import {openEditor} from "./editor.mjs"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, ada, david, jason] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const people = await Promise.all([ada,david,jason].map(token=>openEditor(browser,url,token)))
  await Promise.all(people.map(person=>person.room(1)))
  const sender = people[0].tab
  await sender.getByRole("link",{name:"New Ping",exact:true}).click()
  const picker = sender.getByRole("combobox")
  assert.equal(await picker.getAttribute("autocorrect"),"off")
  assert.equal(await picker.getAttribute("data-1p-ignore"),"true")
  for (const name of ["David","Jason"]) {
    await picker.fill(name)
    await sender.getByRole("option",{name,exact:true}).click()
  }
  await sender.getByRole("button",{name:"Start Ping"}).click()
  await sender.waitForURL("**/rooms/2")

  // A broadcast must leave recipients reading their current room.
  for (const [i, names] of [["David","Jason"],["Ada","Jason"],["Ada","David"]].entries()) {
    const {tab} = people[i]
    const label = names.map(name=>name[0]).join("+")
    const link = tab.getByRole("link",{name:"Ping with "+label,exact:true})
    await link.waitFor()
    assert.equal(await link.getAttribute("href"),"/rooms/2")
    if (i) {
      assert.equal(tab.url(),url+"/rooms/1")
      await link.click()
    }
    await tab.getByRole("link",{name:"Settings for this Ping"}).click()
    await tab.waitForURL("**/rooms/directs/2/edit")
    assert.deepEqual(await tab.locator(".member strong").allTextContents(),names)
  }
} finally {
  await browser.close()
}
