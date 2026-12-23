import assert from "node:assert/strict"
import {launchMedia} from "../../testdata/browser.mjs"

const url = process.argv[2]
const browser = await launchMedia()
try {
  const setup = async () => {
    const page = await browser.newPage()
    // A click waits for animation frames, which WebKit can delay for seconds on a busy machine.
    page.setDefaultTimeout(20000)
    await page.goto(url+"/first_run")
    return page
  }
  const fill = async (page, name) => {
    await page.getByLabel("Name", {exact:true}).fill(name)
    await page.getByLabel("Email address").fill(name+"@example.org")
    await page.getByLabel("Password").fill("first password")
  }
  const save = page => page.getByRole("button", {name:"Save"}).click()
  const signedIn = async page => (await page.context().cookies()).some(c => c.name === "session_token")
  const owner = await setup()
  const late = await setup()
  await fill(late,"Lin")
  await fill(owner,"Ada")
  const file = owner.getByLabel("Add your avatar", {exact:true})
  const preview = owner.locator("#preview")
  const stock = await preview.getAttribute("src")
  await file.setInputFiles("testdata/oversized.png")
  await save(owner)
  await owner.getByRole("alert").filter({hasText:"Avatar is too large"}).waitFor()
  assert.equal(await signedIn(owner),false)
  assert.equal(await file.inputValue(),"")
  assert.equal(await owner.getByLabel("Password").inputValue(),"")
  assert.equal(await preview.getAttribute("src"),stock)

  await fill(owner,"Ada")
  await file.setInputFiles("assets/campfire-icon.png")
  await owner.waitForFunction(() => document.querySelector("#preview").src.startsWith("blob:"))
  await file.setInputFiles([])
  await owner.waitForFunction(src => document.querySelector("#preview").getAttribute("src") === src ||
    document.querySelector("#preview").src === new URL(src, location.href).href, stock)
  await save(owner)
  await owner.waitForURL("**/rooms/1")
  assert.ok(await signedIn(owner))

  // A setup form already open in another browser must lead to sign-in.
  await save(late)
  await late.waitForURL("**/session/new")
  assert.equal(await signedIn(late),false)
  assert.equal(await late.getByLabel("Password",{exact:true}).inputValue(),"")
  await owner.goto(url+"/users/me/profile")
  assert.equal(await owner.getByLabel("Email address").inputValue(),"ada@example.org")
} finally {
  await browser.close()
}
