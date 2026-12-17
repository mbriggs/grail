import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, token] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage({viewport:{width:390,height:844}})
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
  assert.deepEqual(errors,[])
} finally {
  await browser.close()
}
