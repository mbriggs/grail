import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"
import {signedInPage} from "./actions.mjs"

const [url, author, reader] = process.argv.slice(2)
const browser = await launch()
try {
  const profile = await signedInPage(browser,url,author,{javaScriptEnabled:false})
  const room = url+"/rooms/1"
  await profile.goto(room)
  await profile.getByLabel("Message",{exact:true}).fill("Portrait history")
  await profile.getByRole("button",{name:"Send",exact:true}).click()
  await profile.getByText("Portrait history",{exact:true}).waitFor()
  await profile.goto(url+"/users/me/profile")
  const other = await signedInPage(browser,url,reader)
  const picture = async () => {
    // Keep the reader's browser cache warm across visits to the same message.
    await other.goto(room)
    const img = other.locator("article .message__avatar img")
    const src = await img.evaluate(async image => {
      await image.decode()
      return image.src
    })
    assert.equal(src, await profile.locator("#profile-avatar #preview").evaluate(image => image.src))
    return src
  }
  const original = await picture()
  const upload = async (path,width) => {
    await profile.getByLabel("Avatar").setInputFiles(path)
    await profile.getByRole("button",{name:"Upload Avatar"}).click()
    await profile.getByAltText("Your avatar").waitFor()
    const src = await picture()
    assert.equal(await other.locator("article .message__avatar img").evaluate(img => img.naturalWidth),width)
    assert.equal(await other.evaluate(async src => (await fetch(src)).headers.get("content-type"),src),"image/webp")
    return src
  }
  const first = await upload("assets/campfire-icon.png",284)
  assert.notEqual(first, original)
  await profile.getByRole("button",{name:"Remove avatar"}).click()
  await profile.locator("#profile-avatar").getByAltText("Initials").waitFor()
  assert.equal(await picture(),original)
  await profile.getByLabel("Name",{exact:true}).fill("Ada Byron Lovelace")
  await profile.getByRole("button",{name:"Save profile"}).click()
  const initials = await picture()
  assert.notEqual(initials, original)
  assert.match(await other.evaluate(async src => (await fetch(src)).text(),initials),/>ABL<\/text>/)
  const second = await upload("assets/app-icon-192.png",192)
  assert.notEqual(first,second)
  // Leave the HTTP cache intact. A former viewer must return to the
  // session filter even when the browser has already loaded these URLs.
  await other.context().clearCookies()
  for (const src of [initials,second]) {
    const result = await other.evaluate(async src => (await fetch(src,{redirect:"manual"})).type,src)
    assert.equal(result,"opaqueredirect")
  }
} finally {
  await browser.close()
}
