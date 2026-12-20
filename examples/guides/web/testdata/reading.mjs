import assert from "node:assert/strict"

// The first paint must have the right theme even before the site module loads.
async function checkInitialTheme(browser, origin) {
  const page = await browser.newPage({colorScheme:"dark"})
  try {
    await page.route("**/assets/site-*.js", route => route.fulfill({contentType:"text/javascript",body:""}))
    await page.goto(origin)
    const background = () => page.evaluate(() => getComputedStyle(document.body).backgroundColor)
    assert.equal(await background(),"rgb(9, 59, 45)","system dark before site.js")
    await page.evaluate(() => localStorage.setItem("grail-theme","dark"))
    await page.emulateMedia({colorScheme:"light"})
    await page.goto(origin+"/guides")
    assert.equal(await background(),"rgb(9, 59, 45)","saved dark before site.js")
  } finally {
    await page.close()
  }
}

async function checkWithoutScripts(browser, origin) {
  const page = await browser.newPage({javaScriptEnabled:false,colorScheme:"dark"})
  try {
    await page.goto(origin+"/guides/shop")
    const link = page.locator("#low-stock").getByRole("link",{name:"Flag low stock",exact:true})
    assert.equal(await link.getAttribute("href"),"#low-stock")
    for (const [theme,background] of [["dark","rgb(9, 59, 45)"],["light","rgb(252, 249, 237)"]]) {
      await page.emulateMedia({colorScheme:theme})
      assert.equal(await page.evaluate(()=>getComputedStyle(document.body).backgroundColor),background,theme+" without scripts")
      const logo = page.locator(".brand img:visible")
      assert.ok((await logo.getAttribute("src")).startsWith("/assets/display-"+theme+"-"))
    }
  } finally {
    await page.close()
  }
}

async function checkAccessibility(page, path, theme) {
  if (!await page.evaluate(()=>Boolean(window.axe))) await page.addScriptTag({path:process.env.GRAIL_AXE})
  const issues=await page.evaluate(async()=>{
    const {violations}=await window.axe.run()
    return violations.map(({id,nodes})=>[id,nodes[0].target,nodes[0].failureSummary])
  })
  assert.deepEqual(issues,[],path+" in "+theme+" mode")
}

// Check transitions between languages as well as the visible token colors.
const samples = {
  "/guides/forms": {go:{keyword:"func",type:"Input",title:"Validate",property:"InventoryCount",number:"0"}},
  "/guides/shop": {
    bash:{built_in:"bin/grail",type:":integer"},
    grail:{meta:"%}",keyword:"end",property:"InventoryCount",operator:"<",name:"p"},
  },
  "/guides/assets": {grail:{attr:"href",meta:"}}",title:"Path",string:'"site.css"'}},
  "/guides/templates": {html:{name:"turbo-frame"},javascript:{keyword:"await"}},
  "/guides/review-report": {sql:{
    keyword:"SELECT",built_in:"count",meta:"-- params:",title:"ReviewCandidates",
    type:"ReviewRange",variable:":min_reviews",
  }},
  "/guides/stock-view": {json:{attr:'"records"'}},
}

async function checkCode(page, path, response) {
  const source = await page.evaluate(html => {
    const doc = new DOMParser().parseFromString(html,"text/html")
    const text = selector => Array.from(doc.querySelectorAll(selector),code=>code.textContent)
    return {inline:text("article :not(pre) > code"),blocks:text("article pre code")}
  },await response.text())
  const inline = await page.locator("article :not(pre) > code").allTextContents()
  assert.deepEqual(inline,source.inline,"Wrapping changed inline code in "+path)
  const blocks = await page.locator("article pre code").allTextContents()
  assert.deepEqual(blocks,source.blocks,"Highlighting changed the source in "+path)
  if (page.context().browser().browserType().name()==="chromium") {
    const bars = page.locator("article .codebar")
    assert.equal(await bars.count(),source.blocks.length,path)
    for (const [i, example] of source.blocks.entries()) {
      const button = bars.nth(i).getByRole("button",{name:"Copy",exact:true})
      await button.press("Enter")
      await bars.nth(i).getByRole("button",{name:"Copied",exact:true}).waitFor()
      assert.equal(await page.evaluate(()=>navigator.clipboard.readText()),example,path+" example "+(i+1))
    }
  }
  for (const [language,tokens] of Object.entries(samples[path] || {})) {
    const colors = await page.locator("code.language-"+language).evaluateAll((examples,tokens) =>
      Object.entries(tokens).map(([scope,text]) => {
        const token = examples.flatMap(code=>Array.from(code.querySelectorAll(".hljs-"+scope)))
          .find(el=>el.textContent===text)
        return token && getComputedStyle(token).color
      }),tokens)
    assert.ok(colors.every(Boolean),path+" missing "+language+" token in "+JSON.stringify(tokens))
    assert.ok(new Set(colors).size>=Math.min(colors.length,3),path+" indistinguishable "+language+" tokens")
  }
  return blocks
}

async function checkSectionLinks(page, origin) {
  const guide = origin+"/guides/queries"
  const sections = page.locator("aside nav")
  const active = sections.locator('a[aria-current="location"]')
  const check = async hash => {
    await sections.locator(`a[href="${hash}"][aria-current="location"]`).waitFor()
    assert.equal(await active.count(),1)
    assert.equal(await page.locator('details nav [aria-current="location"]').getAttribute("href"),hash)
  }
  await page.goto(guide+"#batches")
  await check("#batches")
  const entries = await page.evaluate(()=>history.length)
  const link = sections.locator('[href="#index"]')
  await link.focus()
  await page.locator("article h2#test").evaluate(h=>h.scrollIntoView())
  await check("#test")
  assert.equal(page.url(),guide+"#batches")
  assert.equal(await page.evaluate(()=>history.length),entries)
  assert.ok(await link.evaluate(a=>a===document.activeElement))
  await page.keyboard.press("Enter")
  await check("#index")
  await sections.locator('[href="#transaction"]').click()
  await check("#transaction")
  await page.evaluate(()=>scrollTo(0,0))
  await active.waitFor({state:"detached"})
  await page.setViewportSize({width:1280,height:350})
  await page.goto(origin+"/guides/forms#optional-file")
  await check("#optional-file")
  assert.ok(await active.evaluate(a=>{
    const name=document.createRange()
    name.selectNodeContents(a)
    const link=name.getBoundingClientRect(), menu=a.closest("aside").getBoundingClientRect()
    return menu.top<=link.top && link.bottom<=menu.bottom
  }),"the marked link should stay visible in a short window")
  await page.setViewportSize({width:1280,height:800})
}

// Visit every page the site claims is ready to read.
export async function readSite(browser, origin) {
  await checkInitialTheme(browser, origin)
  await checkWithoutScripts(browser, origin)
  if (process.env.GRAIL_VERIFY_ALL_EXTERNAL==="1") assert.ok(process.env.GRAIL_AXE,"Set GRAIL_AXE to axe.min.js")
  const permissions = browser.browserType().name()==="chromium" ? ["clipboard-read","clipboard-write"] : []
  const page = await browser.newPage({colorScheme:"dark", permissions})
  page.setDefaultTimeout(6000)
  const examples = new Map()
  const errors = []
  page.on("pageerror", error => errors.push(error.message))
  assert.equal((await page.request.get(origin+"/up")).status(),200)
  const xml = await (await page.request.get(origin+"/sitemap.xml")).text()
  const pages = Array.from(xml.matchAll(/<loc>(.*?)<\/loc>/g), m=>new URL(m[1]).pathname)
  assert.ok(pages.includes("/guides/getting-started"))
  for (const path of pages) {
    const response = await page.goto(origin+path)
    assert.equal(await page.locator("h1").count(),1,path)
    assert.equal(await page.locator("html").getAttribute("data-theme"),"dark",path)
    assert.equal(await page.locator("pre code:not(.hljs)").count(),0,path)
    for (const heading of await page.locator("article :is(h2,h3,h4)[id]").all()) {
      const name = (await heading.textContent()).replace(/\s+/g," ").trim()
      assert.equal(await heading.and(page.getByRole("heading",{name,exact:true})).count(),1,path+" "+name)
      const link = heading.getByRole("link",{name,exact:true})
      assert.equal(decodeURIComponent(await link.getAttribute("href")),"#"+await heading.getAttribute("id"))
    }
    const blocks = await checkCode(page,path,response)
    if (blocks.length) examples.set(path,blocks)
    for (const width of [320,360,768,1280]) {
      await page.setViewportSize({width,height:800})
      // Let the browser deliver resize and media query changes before the audit.
      await page.waitForFunction(() => Array.from(document.querySelectorAll("pre")).every(block =>
        (block.scrollWidth > block.clientWidth) === (block.tabIndex === 0) &&
        block.previousElementSibling.querySelector("button").getAttribute("aria-pressed") === String(innerWidth <= 760)))
      assert.ok(await page.evaluate(()=>document.body.scrollWidth<=innerWidth),path+" at "+width)
      if (path==="/") assert.equal(await page.locator(".figure img:visible").count(),1,"homepage chalice at "+width)
      if (process.env.GRAIL_AXE && width===360) await checkAccessibility(page,path,"dark")
    }
    if (process.env.GRAIL_AXE) {
      await page.emulateMedia({colorScheme:"light"})
      await page.goto(origin+path)
      assert.equal(await page.locator("html").getAttribute("data-theme"),"light",path)
      await checkAccessibility(page,path,"light")
      await page.emulateMedia({colorScheme:"dark"})
    }
  }
  assert.deepEqual(errors,[])

  await page.goto(origin)
  await page.setViewportSize({width:761,height:800})
  assert.ok(await page.evaluate(()=>{
    const root=document.documentElement
    root.style.fontSize="125%"
    const bottom=document.querySelector("header").getBoundingClientRect().bottom
    const fits=Array.from(document.querySelectorAll("header a,header button")).every(el=>el.getBoundingClientRect().bottom<=bottom)
    root.style.removeProperty("font-size")
    return fits
  }),"enlarged navigation stays in the header")
  await page.setViewportSize({width:1280,height:800})
  assert.equal(await page.locator("header").getByRole("link",{name:"GitHub"}).getAttribute("href"),"https://github.com/mbriggs/grail")
  const brand=page.getByRole("link",{name:"Grail",exact:true})
  for(const theme of ["dark","light","dark"]) {
    if(await page.locator("html").getAttribute("data-theme")!==theme) await page.locator("#theme").click()
    for(const container of [brand,page.locator(".figure")]) {
      const logo=container.locator("img:visible")
      assert.equal(await logo.count(),1)
      assert.ok((await logo.getAttribute("src")).startsWith("/assets/display-"+theme+"-"))
      assert.ok(await logo.evaluate(img=>img.complete && img.naturalWidth>0))
    }
  }
  await checkSectionLinks(page, origin)
  await page.goto(origin+"/api")
  const packages = await page.locator(".packages section").evaluateAll(rows => rows.map(row => [
    row.querySelector("h2 a").href.split("github.com/mbriggs/grail/")[1],
    row.querySelector(":scope > a").getAttribute("href"),
  ]))
  const webtest=page.locator(".packages section").filter({has:page.getByRole("heading",{name:/^web\/webtest /})})
  assert.equal(await webtest.locator(":scope > a").getAttribute("href"),"/guides/testing")
  const web=page.locator(".packages section").filter({has:page.getByRole("heading",{name:/^web /})})
  assert.equal(await web.locator(":scope > a").getAttribute("href"),"/guides/routing")
  const arel=page.locator(".packages section").filter({has:page.getByRole("heading",{name:/^arel /})})
  assert.equal(await arel.locator("h2 a").getAttribute("href"),"https://pkg.go.dev/github.com/mbriggs/grail/arel")
  await arel.getByRole("link",{name:"Rank products by review count"}).click()
  await page.waitForURL("**/guides/review-report")

  await page.goto(origin)
  await page.getByRole("link",{name:"Blog",exact:true}).click()
  await page.getByRole("link",{name:/The second product broke the tutorial/}).click()
  await page.getByRole("link",{name:"import exercise"}).click()
  await page.waitForURL("**/guides/transactions#import")
  await page.locator("h2#import").waitFor()
  await page.goto(origin+"/guides/shop")
  // A separate permalink label used to make the heading announce its title twice.
  const section = page.getByRole("heading",{name:"Flag low stock",exact:true})
  assert.equal(await section.count(),1,"The heading should name the section once")
  const permalink = section.getByRole("link",{name:"Flag low stock",exact:true})
  assert.equal(await permalink.getAttribute("href"),"#low-stock")
  const macWebKit = process.platform === "darwin" && browser.browserType().name() === "webkit"
  await page.keyboard.press(macWebKit ? "Alt+Tab" : "Tab")
  assert.equal(await page.locator(":focus").getAttribute("href"),"#main")
  await page.keyboard.press("Enter")
  await page.waitForURL("**#main")
  const search = page.locator("#search")
  await search.focus()
  await page.keyboard.press("Enter")
  const box = page.getByRole("searchbox")
  await box.fill("stock")
  const results = page.getByRole("navigation",{name:"Search results"})
  const links = results.getByRole("link")
  await links.nth(1).waitFor()
  for (const [name,guide] of packages) {
    await box.fill(name)
    assert.equal(await links.first().getAttribute("href"),guide,name)
  }
  for (const [term,target] of [
    ["test a change","testing"], ["authentication","authentication"],
    ["web request","routing#member"], ["web.Controller","routing#member"],
    ["webtest.Session","testing#guest"], ["webtest.AssertRedirect","testing#guest"],
    ["request test","testing#guest"], ["request tests","testing#guest"],
    ["save a record","records"], ["IsPersisted","records#draft"],
    ["lost update","records#overwrite"],
    ["composite primary key","composite-keys#key"], ["FindMany","composite-keys#correct"],
    ["replication lag","replicas#freshness"],
    ["background jobs","restocks#install"], ["login","authentication#install"], ["routes","routing#map"],
    ["password reset","password-reset"], ["cache","cache"], ["json","partial-updates"],
    ["rollback","reviews#rollback"], ["SQL","review-report#generate"], ["CSRF","testing#handler"],
    ["webtest","testing"], ["github.com/mbriggs/grail/web/webtest","testing"],
    ["webtest.AssertValue","testing#limits"], ["testapp.Database","records#draft"],
    ["testdb.PostgresTx","testing#isolation"],
  ]) {
    await box.fill(term)
    assert.equal(await links.first().getAttribute("href"),"/guides/"+target,term)
  }
  assert.equal(await links.first().locator("mark").textContent(),"testdb.PostgresTx")
  for (const term of ["##","](/guides/"]) {
    await box.fill(term)
    assert.equal(await links.count(),0,term)
  }
  await box.fill("stock")
  await page.setViewportSize({width:320,height:640})
  await results.evaluate(nav => nav.scrollTop=nav.scrollHeight)
  assert.ok(await results.evaluate(nav => nav.scrollTop>0 && nav.scrollWidth<=nav.clientWidth))
  assert.ok(await box.evaluate(el => el.getBoundingClientRect().top>=0))
  await box.fill("flag low")
  assert.equal(await results.evaluate(nav=>nav.scrollTop),0)
  await box.fill("stock")
  if (process.env.GRAIL_AXE) await checkAccessibility(page,"search results","dark")
  for (const [key,index] of [["ArrowDown",0],["ArrowDown",1],["ArrowUp",0]]) {
    await page.keyboard.press(key)
    assert.ok(await links.nth(index).evaluate(a=>document.activeElement===a),key)
  }
  await page.keyboard.press("Escape")
  assert.ok(await search.evaluate(button=>document.activeElement===button))
  await page.setViewportSize({width:360,height:760})
  await page.locator("summary").click()
  await page.locator('details a[href="#low-stock"]').click()
  await page.waitForURL("**#low-stock")
  await page.goto(origin+"/guides/templates#frames")
  await page.evaluate(()=>document.fonts.ready)
  const file = page.locator("#frames ~ p code").filter({hasText:"products_controller.go"})
  assert.equal(await file.textContent(),"web/controllers/products/products_controller.go","Keep the path copyable")
  const lines = await file.evaluate(el=>{
    const range = document.createRange()
    range.selectNodeContents(el.lastChild)
    range.setStart(el.lastChild,el.lastChild.length-"products_controller.go".length)
    return range.getClientRects().length
  })
  assert.equal(lines,1,"Keep the filename on one line")
  await page.goto(origin+"/guides/restocks#sale")
  const code = page.locator("#sale ~ pre").first()
  assert.match(await code.textContent(), /func SellOne\(/)
  const wrap = page.locator("#sale ~ .codebar").first().getByRole("button",{name:"Wrap",exact:true})
  const fits = () => code.evaluate(el=>el.scrollWidth<=el.clientWidth)
  assert.ok(await fits())
  // The signature wraps farther in than the first statement in its body.
  const [first,continuation,statement] = await code.evaluate(el=>{
    const words = [...el.querySelectorAll(".hljs-keyword")]
    const find = value => words.find(word=>word.textContent===value)
    const start = find("func"), next = find("return")
    const signature = document.createRange()
    signature.setStartBefore(start)
    signature.setEndBefore(next)
    const first = start.getBoundingClientRect()
    const continuation = [...signature.getClientRects()].find(rect=>rect.top>=first.bottom && rect.width>0)
    return [first.left,continuation?.left,next.getBoundingClientRect().left]
  })
  assert.ok(first < statement && statement < continuation,"distinguish a wrapped line from the next statement")
  await wrap.click()
  assert.equal(await wrap.getAttribute("aria-pressed"),"false")
  assert.equal(await fits(),false)
  assert.equal(await code.getAttribute("tabindex"),"0")
  await wrap.click()
  assert.ok(await fits())
  assert.equal(await code.getAttribute("tabindex"),null)
  await page.goto(origin+"/guides")
  const path=page.getByRole("navigation",{name:"Build the shop"})
  const steps=await path.getByRole("link").evaluateAll(links=>links.map(link=>link.pathname))
  assert.deepEqual(steps,["shop","forms","authentication","password-reset","portrait","restocks","deployment"].map(slug=>"/guides/"+slug))
  for (const step of steps) assert.ok(examples.has(step),step)
  const jump=page.getByRole("navigation",{name:"Guide topics"}).getByRole("link",{name:"Run the shop"})
  await jump.focus()
  await page.keyboard.press("Enter")
  await page.waitForURL("**#operations")
  await page.keyboard.press(macWebKit ? "Alt+Tab" : "Tab")
  assert.equal(await page.locator(":focus").getAttribute("href"),"/guides/testing")
  await page.goto(origin+steps[0])
  for (const step of steps.slice(1)) {
    await page.locator("article .path a").click()
    await page.waitForURL(origin+step)
  }
  assert.equal(await page.locator("article .path a").count(),0)
  await page.close()
  return examples
}
