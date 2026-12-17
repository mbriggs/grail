import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, token] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const context = await browser.newContext({viewport:{width:390,height:844}})
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.context().addCookies([{url,name:"session_token",value:token}])
  const errors = []
  page.on("pageerror", error => errors.push(error))
  await page.goto(url+"/rooms/closeds/new")
  const search = page.getByRole("searchbox",{name:"Filter people"})
  for (const [text,...names] of [
    ["mary","Mary Ann Lee","Mary Brown"],["mary ann","Mary Ann Lee"],
    ["o'brien","Sean O'Brien"],["dr.","Dr. Who"],["3d","3D Studio"],
    ['"the rock"','Dwayne "The Rock" Johnson'],["дав","Давид"]
  ]) {
    await search.fill(text)
    await page.getByLabel(names[0],{exact:true}).waitFor()
    assert.deepEqual(await page.getByRole("checkbox").evaluateAll(boxes=>boxes.map(box=>box.labels[0].textContent.trim())),names)
  }
  await page.getByLabel("Давид").check()
  await search.fill("mary")
  await page.getByLabel("Mary Brown").check()
  await page.getByLabel("Room name").fill("Book club")
  await page.getByRole("button",{name:"Save room"}).click()
  await page.waitForURL("**/rooms/3")
  await page.goto(url+"/rooms/closeds/3/edit")
  for (const name of ["Давид","Mary Brown"]) assert.ok(await page.getByLabel(name).isChecked())
  await page.goto(url+"/rooms/directs/new")
  const ping = page.getByRole("combobox")
  const option = name=>page.getByRole("option",{name,exact:true})
  const submit = page.getByRole("button",{name:"Start Ping"})
  assert.ok(await submit.isDisabled())
  await ping.fill("mary")
  await option("Mary Ann Lee").waitFor()
  await ping.press("ArrowDown")
  assert.equal(await ping.getAttribute("aria-activedescendant"),await option("Mary Brown").getAttribute("id"))
  await ping.press("Tab")
  await page.getByRole("button",{name:"Remove Mary Brown"}).click()
  assert.ok(await submit.isDisabled())
  await ping.fill("Jas")
  await option("Jason").waitFor()
  await ping.press("Enter")
  const chip = name=>page.getByRole("button",{name:"Remove "+name,exact:true})
  await chip("Jason").waitFor()
  await chip("Jason").locator("img").evaluate(img=>img.decode())
  await ping.fill("a")
  await option("Mary Ann Lee").waitFor()
  assert.equal(await option("Jason").count(),0)
  assert.equal(await option("Ada").count(),0)
  await ping.fill("дав")
  await option("Давид").click()
  await chip("Давид").waitFor()
  await ping.press("Backspace")
  await chip("Давид").waitFor({state:"detached"})
  await ping.fill("kev")
  await option("<em>Kevin</em>").waitFor()
  assert.equal(await page.locator("[role=option] em").count(),0)
  await ping.press("Escape")
  await option("<em>Kevin</em>").waitFor({state:"hidden"})
  await submit.click()
  await page.getByRole("heading",{name:"Jason",exact:true}).waitFor()
  // A second tab starts a ping from the mobile sidebar. Both tabs must
  // replace the suggestion with the same direct room after the broadcast.
  const other = await context.newPage()
  await other.goto(url+"/rooms/1")
  const suggestion = tab=>tab.getByRole("button",{name:"Start a ping with Mary Brown",exact:true})
  for (const tab of [page,other]) {
    await tab.getByRole("button",{name:"Room menu"}).click()
    await suggestion(tab).waitFor()
    assert.equal(await suggestion(tab).innerText(),"Mary")
    assert.deepEqual(await tab.locator("#rooms > *").evaluateAll(nodes=>nodes.map(n=>n.dataset.room ?? n.className)),["4","ping-suggestions","1","3","2"])
    await suggestion(tab).locator("img").evaluate(img=>img.decode())
    assert.equal(await tab.getByRole("button",{name:"Start a ping with Jason"}).count(),0)
  }
  await suggestion(other).click()
  await other.waitForURL("**/rooms/5")
  await other.getByRole("heading",{name:"Mary Brown",exact:true}).waitFor()
  await page.locator('#rooms a[href="/rooms/5"]').waitFor()
  assert.equal(await suggestion(page).count(),0)
  assert.deepEqual(errors,[])
} finally {
  await browser.close()
}
