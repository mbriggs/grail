import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"

const [url,admin,second] = process.argv.slice(2)

async function checkSafeArea(browser) {
  const page = await browser.newPage({isMobile:true,hasTouch:true})
  page.setDefaultTimeout(5000)
  await page.context().addCookies([{url,name:"session_token",value:admin}])
  const screen = await page.context().newCDPSession(page)
  for (const [path,controls] of [
    ["/rooms/1",[".room-header",".search-link"]],
    ["/searches?q=hello",[".search-tools h2","#search-results"]]
  ]) {
    await page.goto(url+path)
    if (path === "/rooms/1") await page.locator("#composer [contenteditable=true]").waitFor()
    for (const [width,height,top,right,bottom,left] of [
      [390,844,48,0,34,0], [844,390,0,48,21,0], [844,390,0,0,21,48]
    ]) {
      await page.setViewportSize({width,height})
      await screen.send("Emulation.setSafeAreaInsetsOverride",{insets:{top,right,bottom,left}})
      await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
      const selectors = ["main > form",...controls]
      if (path === "/rooms/1") selectors.push(width < 640 ? "#menu-toggle" : "#room-menu")
      for (const selector of selectors) {
        const box = await page.locator(selector).boundingBox()
        assert.ok(box && box.x >= left && box.x+box.width <= width-right && box.y >= top && box.y+box.height <= height-bottom,
          JSON.stringify({path,selector,box,top,right,bottom,left}))
      }
    }
  }
  await page.close()
}

const browser = await launch()
try {
  await checkSafeArea(browser)
  const context = await browser.newContext({colorScheme:"light"})
  context.setDefaultTimeout(5000)
  await context.addCookies([{url,name:"session_token",value:admin}])
  const page = await context.newPage()
  const profile = url+"/users/me/profile"
  const check = async (choice, background) => {
    await page.waitForFunction(color => getComputedStyle(document.body).backgroundColor === color,
      background === "dark" ? "oklch(0 0 0)" : "oklch(1 0 0)")
    assert.equal(await page.locator("html").getAttribute("data-color-scheme"), choice === "auto" ? null : choice)
    for (const [scheme, color] of [["light","#ffffff"],["dark","#000000"]]) {
      const meta = page.locator(`meta[name="theme-color"][content="${color}"]`)
      assert.equal(await meta.getAttribute("media"), choice === "auto" ? `(prefers-color-scheme: ${scheme})` : choice === scheme ? "all" : "not all")
    }
    if (page.url() !== profile) return
    const controls = await page.getByRole("group",{name:"Appearance"}).evaluate(group => {
      const form = document.createElement("form")
      form.append(group.cloneNode(true))
      const selected = [...new FormData(form)]
      for (const radio of form.querySelectorAll("input")) radio.checked = false
      return {selected, cleared:[...new FormData(form)], posted:[...document.forms].some(f => new FormData(f).has("color_scheme"))}
    })
    assert.deepEqual(controls,{selected:[["color_scheme",choice]], cleared:[], posted:false})
  }
  await page.goto(profile)
  assert.equal(await page.title(),"Ada")
  const forms = await page.evaluate(() => Array.from(document.forms, form => new FormData(form).getAll("authenticity_token")))
  assert.ok(forms.length >= 3 && forms[0][0])
  for (const tokens of forms) assert.deepEqual(tokens,[forms[0][0]])
  await check("auto","light")
  for (const width of [390,1280]) {
    await page.setViewportSize({width,height:844})
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth <= innerWidth))
    if (process.env.ONCE_CAPTURE) {
      await page.getByRole("group",{name:"Appearance"}).screenshot({path:process.env.ONCE_CAPTURE+"appearance-"+width+".png"})
    }
  }
  await page.getByLabel("Always dark").check()
  await check("dark","dark")
  await page.reload()
  await check("dark","dark")
  await page.emulateMedia({colorScheme:"dark"})
  await page.getByLabel("Always light").check()
  await check("light","light")
  await page.getByLabel("Same as device").check()
  await check("auto","dark")
  await page.reload()
  await check("auto","dark")

  const other = await context.newPage()
  await other.goto(profile)
  await other.getByLabel("Always light").check()
  await page.evaluate(()=>document.dispatchEvent(new Event("visibilitychange")))
  await check("light","light")
  await page.goto(url+"/rooms/1")
  await check("light","light")
  const errors = []
  // A visit may interrupt the last one's animation, which Turbo doesn't catch.
  const skipped = "Transition was skipped. New ViewTransition started"
  page.on("pageerror", ({message}) => { if (message !== skipped) errors.push(message) })
  const composer = page.locator("#composer [contenteditable=true]")
  async function room(id) {
    await page.locator(`#messages_room_${id}[data-connected]`).waitFor({state:"attached"})
    assert.equal(await page.evaluate(() => window.originalDocument === document), true)
    const subscriptions = await page.evaluate(async () => {
      const {cable} = await import("/assets/turbo.min.js")
      const consumer = await cable.getConsumer()
      return consumer.subscriptions.subscriptions.map(s => JSON.parse(s.identifier))
    })
    assert.deepEqual(subscriptions.map(s => s.channel).sort(),
      ["PresenceChannel","RoomMessagesChannel","SidebarChannel","TypingNotificationsChannel"])
    assert.deepEqual(subscriptions.filter(s => s.room_id).map(s => s.room_id), [id,id])
    assert.equal(subscriptions.find(s => s.channel === "RoomMessagesChannel").signed_stream_name,
      await page.locator("[data-stream]").getAttribute("data-stream"))
  }
  await page.evaluate(() => window.originalDocument = document)
  await room(1)
  await composer.pressSequentially("Draft in one")
  await other.getByLabel("Always dark").check()
  await page.getByRole("link",{name:"HQ",exact:true}).click()
  await room(2)
  assert.equal((await composer.innerText()).trim(), "")
  await composer.pressSequentially("Draft in two")
  await check("dark","dark")
  await page.goBack()
  await room(1)
  assert.equal((await composer.innerText()).trim(), "Draft in one")
  await page.goForward()
  await room(2)
  assert.equal((await composer.innerText()).trim(), "Draft in two")
  await check("dark","dark")

  // A sign-in in another tab must replace the authenticated socket too.
  await context.addCookies([{url,name:"session_token",value:second}])
  await page.locator('#rooms a[href="/rooms/1"]').click()
  await page.locator('[data-stream][data-connected][data-viewer="2"]').waitFor({state:"attached"})
  assert.equal(await page.evaluate(() => window.originalDocument), undefined)
  assert.equal((await composer.innerText()).trim(), "")
  assert.deepEqual(errors, [])
  await page.goto(profile)
  assert.equal(await page.title(),"<em>Kevin</em>")
  await check("dark","dark")
  await page.evaluate(() => {
    document.cookie = "color_scheme=unknown; path=/"
    document.dispatchEvent(new Event("visibilitychange"))
  })
  await check("auto","dark")

  // The initial document must paint correctly even before scripts run.
  const plain = await browser.newContext({javaScriptEnabled:false,colorScheme:"light"})
  plain.setDefaultTimeout(5000)
  await plain.addCookies([{url,name:"session_token",value:admin}])
  const initial = await plain.newPage()
  for (const value of ["dark","invalid"]) {
    await plain.addCookies([{url,name:"color_scheme",value}])
    await initial.goto(profile)
    assert.equal(await initial.locator('[name=color_scheme]:checked').inputValue(),value === "dark" ? "dark" : "auto")
    assert.equal(await initial.locator("html").getAttribute("data-color-scheme"),value === "dark" ? "dark" : null)
    assert.equal(await initial.locator('meta[content="#000000"]').getAttribute("media"),value === "dark" ? "all" : "(prefers-color-scheme: dark)")
  }
} finally {
  await browser.close()
}
