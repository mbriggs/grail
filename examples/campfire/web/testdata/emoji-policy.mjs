import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"
import {signedInPage, toggleSetting} from "./actions.mjs"

const [url, owner, creator] = process.argv.slice(2)
const browser = await launch()
try {
  const admin = await signedInPage(browser, url, owner)
  const member = await signedInPage(browser, url, creator, {javaScriptEnabled:false})
  const list = url+"/account/custom_emojis"
  const prepare = async (page, name) => {
    await page.getByLabel("Choose an image").setInputFiles("assets/campfire-icon.png")
    await page.getByLabel("Name the emoji").fill(name)
  }
  const add = page => page.getByRole("button",{name:"Add emoji"})
  const remove = (page,name) => page.getByRole("button",{name:"Remove :"+name+":"})
  await member.goto(list)
  await prepare(member, ":Wave:")
  await add(member).click()
  await remove(member,"wave").waitFor()
  await prepare(member, "sun")

  // The admin changes the rule while the member's second upload is ready.
  await admin.goto(url+"/account/edit")
  const restriction = admin.getByRole("checkbox",{name:"Must be admin to add custom emoji"})
  await toggleSetting(restriction)
  assert.ok(await restriction.isChecked())
  const refused = member.waitForResponse(r => r.url() === list && r.request().method() === "POST")
  await add(member).click()
  assert.equal((await refused).status(),403)

  await admin.goto(list)
  await remove(admin,"wave").waitFor()
  assert.equal(await admin.getByAltText(":sun:").count(),0)
  await prepare(admin, "sun")
  await add(admin).click()
  await remove(admin,"sun").waitFor()
  await member.goto(list)
  await member.getByAltText(":sun:").waitFor()
  assert.equal(await add(member).count(),0)
  assert.equal(await remove(member,"sun").count(),0)
  await remove(member,"wave").click()
  await member.getByAltText(":wave:").waitFor({state:"detached"})
  await member.getByAltText(":sun:").waitFor()
  await admin.reload()
  assert.equal(await remove(admin,"wave").count(),0)
} finally {
  await browser.close()
}
