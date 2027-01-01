import assert from "node:assert/strict"
import {launchMedia} from "../../testdata/browser.mjs"

const url = process.argv[2]
const browser = await launchMedia()
try {
  const outdated = await browser.newPage({colorScheme:"dark", reducedMotion:"reduce",userAgent:"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:109.0) Gecko/20100101 Firefox/114.0"})
  await outdated.goto(url + "/session/new")
  assert.equal(await outdated.locator("h1").innerText(),"Upgrade to a supported web browser")
  assert.deepEqual(await outdated.locator(".browser span").allTextContents(),["17.2+","120+","121+","104+"])
  assert.ok(await outdated.locator(".browser img").evaluateAll(images => images.every(i => i.naturalWidth > 0)))
  for (const width of [390,1280]) {
    await outdated.setViewportSize({width,height:844})
    await outdated.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
    assert.ok(await outdated.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
    if (process.env.ONCE_CAPTURE) await outdated.screenshot({path:process.env.ONCE_CAPTURE+"browser-"+width+".png"})
  }
  await outdated.getByLabel("Translate").click()
  assert.equal(await outdated.locator("details[open] dd").count(),7)
  // Once resets Capybara between tests. Playwright isolates each new context.
  const probes = () => [document.cookie.includes("probe=1"), localStorage.getItem("probe"), sessionStorage.getItem("probe")]
  await outdated.evaluate(() => {
    document.cookie = "probe=1; path=/"
    localStorage.setItem("probe","1")
    sessionStorage.setItem("probe","1")
  })
  assert.deepEqual(await outdated.evaluate(probes),[true,"1","1"])
  await outdated.close()
  const page = await browser.newPage({colorScheme:"dark", reducedMotion:"reduce"})
  page.setDefaultTimeout(5000)
  const errors = []
  page.on("pageerror", e => errors.push(e))
  const missing = await page.goto(url + "/no-such-page")
  assert.equal(missing.status(),404)
  assert.equal(await page.title(),"We can’t find that (404)")
  const back = page.getByRole("link",{name:"Go back"})
  assert.equal(await back.getAttribute("href"),"/")
  await back.click()
  await page.waitForURL("**/session/new*")
  const target = "/account/edit?section=style&tab=one%20two"
  await page.goto(url + target)
  assert.deepEqual(await page.evaluate(probes),[false,null,null])
  assert.equal(await page.title(),"Sign in")
  assert.equal(await page.locator("legend").innerText(),"37signals")
  const email = page.getByLabel("Email address")
  const password = page.getByLabel("Password")
  // Browsers apply autofocus when they next draw, which can follow the load event.
  await page.waitForFunction(e => e === document.activeElement, await email.elementHandle())
  assert.equal(await password.getAttribute("maxlength"),"72")
  assert.equal(await page.getByText("Forgot your password?").getAttribute("href"),"/session/password_resets/new")
  assert.equal(await page.getByRole("link",{name:"david@37signals.com"}).getAttribute("href"),"mailto:david@37signals.com")
  for (const width of [390,1280]) {
    await page.setViewportSize({width,height:844})
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
    const panel = await page.locator(".panel").boundingBox()
    assert.ok(Math.abs(panel.x*2 + panel.width - width) < 2)
    assert.ok(await page.getByAltText("Account logo").evaluate(e => e.naturalWidth > 0))
    if (process.env.ONCE_CAPTURE) await page.screenshot({path:process.env.ONCE_CAPTURE+width+".png",caret:"initial"})
  }
  for (const width of [390,1280]) {
    await page.setViewportSize({width,height:844})
    const menus = await page.locator("details").all()
    assert.equal(menus.length,2)
    for (const menu of menus) {
      await menu.locator("summary").click()
      assert.equal(await menu.locator("dd").count(),7)
      const box = await menu.locator(".language-list-menu").boundingBox()
      assert.ok(box.x >= 0 && box.x + box.width <= width, JSON.stringify(box))
      await page.keyboard.press("Escape")
      await menu.locator("dl").waitFor({state:"hidden"})
    }
  }
  await email.fill("ada@example.org")
  await password.fill("do not echo")
  const submit = page.getByRole("button",{name:"Go",exact:true})
  await submit.click()
  await page.locator(".panel.shake").waitFor()
  const loginError = page.getByRole("alert")
  assert.match(await loginError.innerText(),/password/)
  assert.ok((await loginError.boundingBox()).height > 10)
  assert.equal(await password.inputValue(),"")
  assert.equal(await email.inputValue(),"ada@example.org")
  // Another request in the same session must not change this form's destination.
  const background = await page.evaluate(async () => (await fetch("/rooms/1")).url)
  assert.equal(new URL(background).searchParams.get("return_to"), "/rooms/1")
  await password.fill("secret123456")
  await submit.click()
  await page.waitForURL(url + target)
  await page.getByLabel("Account name").waitFor()
  const hasDestination = async tab => (await tab.context().cookies()).some(c => c.name === "sign_in_destination")
  assert.equal(await hasDestination(page),false)
  const context = await browser.newContext({colorScheme:"dark", reducedMotion:"reduce"})
  const recovery = await context.newPage()
  recovery.setDefaultTimeout(5000)
  recovery.on("pageerror", e => errors.push(e))
  async function capture(stage) {
    for (const width of [390,1280]) {
      await recovery.setViewportSize({width,height:844})
      await recovery.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
      const box = await recovery.locator(".panel").boundingBox()
      assert.ok(Math.abs(box.x*2 + box.width - width) < 2)
      if (process.env.ONCE_CAPTURE) await recovery.screenshot({path:process.env.ONCE_CAPTURE+stage+"-"+width+".png",caret:"initial"})
    }
  }
  async function requestReset(tab) {
    await tab.getByLabel("Email address").fill("ada@example.org")
    const submission = tab.waitForResponse(r => r.request().method() === "POST" && r.url() === url + "/session/password_resets")
    await tab.getByRole("button",{name:"Email me a link"}).click()
    const response = await submission
    assert.equal(response.status(),302)
    await tab.getByText(/Check your email/).waitFor()
    const observed = await tab.request.get(process.argv[4])
    assert.equal(observed.status(),200)
    const requestID = observed.headers()["x-request-id"]
    assert.ok(requestID)
    const browserID = await response.headerValue("x-request-id")
    if (browser.browserType().name() !== "webkit" || browserID !== null) assert.equal(browserID,requestID)
    assert.equal(await tab.getByRole("status").filter({hasText:"Check your email"}).count(),1)
    await tab.locator(".flash img[src*='/check-']").evaluate(img => img.decode())
    const mail = await tab.request.post(process.argv[3])
    assert.equal(mail.status(),200)
    assert.equal(mail.headers()["x-job-request-id"],requestID)
    const reset = new URL(await mail.text(),url)
    assert.equal(reset.origin,url)
    assert.equal(reset.search,"")
    return reset.href
  }
  await recovery.goto(url + "/session/new")
  await recovery.getByText("Forgot your password?").click()
  await recovery.getByText(/We'll email you a link/).waitFor()
  await capture("request")
  const link = await requestReset(recovery)
  const edit = await recovery.goto(link)
  assert.equal(edit.headers()["referrer-policy"],"no-referrer")
  const username = recovery.locator("input[autocomplete=username]")
  assert.equal(await username.inputValue(),"ada@example.org")
  assert.ok(await username.isHidden())
  await capture("change")
  await username.evaluate(e => {e.value="pat@example.org"})
  await recovery.getByLabel("New password").fill("a new secret123456")
  await recovery.getByRole("button",{name:"Save and sign in"}).click()
  await recovery.waitForURL(url + "/rooms/1")
  await recovery.getByRole("link",{name:"Edit profile"}).click()
  assert.equal(await recovery.getByLabel("Email address").inputValue(),"ada@example.org")
  await page.reload()
  await page.waitForURL("**/session/new*")
  await recovery.goto(link)
  await recovery.getByRole("status").filter({hasText:"That link has expired"}).waitFor()

  // A second tab still has an editable profile when the first logs out.
  const profile = url + "/users/me/profile"
  const editor = await context.newPage()
  editor.setDefaultTimeout(5000)
  editor.on("pageerror", e => errors.push(e))
  await editor.goto(profile)
  assert.equal(await editor.getByLabel("Name",{exact:true}).getAttribute("data-1p-ignore"),"true")
  const bio = editor.getByLabel("Bio",{exact:true})
  await bio.fill("Keep this edit")
  const current = editor.getByLabel("Current password")
  const replacement = editor.getByLabel("New password")
  await current.fill("incorrect challenge")
  await replacement.fill("unsaved replacement")
  await editor.getByRole("button",{name:"Save profile"}).click()
  await editor.getByRole("alert").filter({hasText:"That isn't your current password."}).waitFor()
  assert.equal(await bio.inputValue(),"Keep this edit")
  for (const field of [current,replacement]) {
    assert.equal(await field.getAttribute("type"),"password")
    assert.equal(await field.getAttribute("value"),null)
    assert.equal(await field.inputValue(),"")
  }
  assert.doesNotMatch(await editor.content(),/incorrect challenge|unsaved replacement/)

  await bio.fill("Stale edit")
  await recovery.goto(profile)
  await recovery.getByRole("button",{name:"Log out"}).click()
  await recovery.waitForURL("**/session/new*")
  const stale = editor.waitForResponse(r => r.request().method()==="POST" && r.url()===profile)
  await editor.getByRole("button",{name:"Save profile"}).click()
  assert.equal((await stale).status(),403)
  await editor.getByRole("alert").filter({hasText:"This was not saved."}).waitFor()
  assert.equal(await bio.inputValue(),"Stale edit")

  // Only the browser remembers the destination while the link travels by mail.
  const destination = profile + "?tab=one%20two&filter=all"
  await editor.goto(destination)
  assert.equal(new URL(editor.url()).pathname,"/session/new")
  assert.equal(await hasDestination(editor),true)
  await editor.getByText("Forgot your password?").click()
  const next = await requestReset(editor)
  await editor.evaluate(() => fetch("/rooms/1").then(r => r.text()))
  await recovery.goto(next)
  await recovery.getByLabel("New password").fill("another secret123456")
  await recovery.getByRole("button",{name:"Save and sign in"}).click()
  await recovery.waitForURL(destination)
  assert.equal(await hasDestination(recovery),false)
  assert.equal(await recovery.getByLabel("Bio",{exact:true}).inputValue(),"")
  assert.deepEqual(errors,[])
} finally {
  await browser.close()
}
