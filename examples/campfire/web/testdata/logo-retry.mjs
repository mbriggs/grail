import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"
import {signedInPage} from "./actions.mjs"

const [url, token] = process.argv.slice(2)
const browser = await launch()
try {
  const page = await signedInPage(browser, url, token, {javaScriptEnabled:false})
  await page.goto(url+"/account/edit")
  const name = page.getByLabel("Account name", {exact:true})
  const original = await name.inputValue()
  const image = page.getByAltText("Account logo")
  const stock = await image.getAttribute("src")
  const chooser = page.getByLabel("Account logo")
  const submit = page.getByRole("button", {name:"Upload Account logo"})
  const remove = page.getByRole("button", {name:"Delete logo"})

  await name.fill("Unsubmitted name")
  await chooser.setInputFiles({name:"broken.png", mimeType:"image/png", buffer:Buffer.from("bad")})
  await submit.click()
  await page.getByRole("alert").filter({hasText:"Logo is too large"}).waitFor()
  assert.ok((await page.getByRole("alert").boundingBox()).height > 10, "feedback is clipped")
  assert.equal(await chooser.inputValue(),"")
  assert.equal(await image.getAttribute("src"),stock)
  assert.equal(await name.inputValue(),original)
  assert.equal(await remove.count(),0)

  await name.fill("Another draft")
  await chooser.setInputFiles("assets/campfire-icon.png")
  await submit.click()
  await remove.waitFor()
  assert.notEqual(await image.getAttribute("src"),stock)
  assert.equal(await name.inputValue(),original)
  assert.equal(await page.getByText("Logo is too large",{exact:false}).count(),0)
  await remove.click()
  await remove.waitFor({state:"detached"})
  assert.equal(await image.getAttribute("src"),stock)
} finally {
  await browser.close()
}
