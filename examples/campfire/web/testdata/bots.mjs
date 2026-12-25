import {delayedFrame} from "./actions.mjs"
import {cableConnection} from "./connection.mjs"
import {execFileSync} from "node:child_process"
import assert from "node:assert/strict"
import {launch, privateClipboard} from "../../testdata/browser.mjs"

const [url,admin,worker] = process.argv.slice(2)
const browser = await launch()
try {
  const context = await browser.newContext()
  await privateClipboard(context)
  await context.addCookies([{url,name:"session_token",value:admin}])
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  const click = name => page.getByRole("button",{name,exact:true}).or(page.getByRole("link",{name,exact:true})).click()
  const command = page.locator(".bot input").first()
  const transitionName = element => element.evaluate(el => getComputedStyle(el).viewTransitionName)
  const edit = async () => {
    const link = page.getByRole("link",{name:"Edit Bender"})
    assert.equal(await transitionName(link), "chat-bot-3")
    await link.click()
    await page.waitForURL(url+"/account/bots/3/edit")
    assert.equal(await transitionName(page.locator(".panel")), "chat-bot-3")
  }
  const reset = () => click("Generate a new key")
  async function panel(name, check) {
    for (const [width,colorScheme] of [[1280,"light"],[375,"dark"]]) {
      await page.emulateMedia({colorScheme})
      await page.setViewportSize({width,height:width===375?720:844})
      await page.evaluate(() => document.fonts.ready)
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth),width)
      await check(colorScheme)
      if (process.env.ONCE_CAPTURE) await page.screenshot({
        path:process.env.ONCE_CAPTURE+name+"-"+width+".png", animations:"disabled",
        style:"input[readonly],input[type=url]{color:transparent!important}"
      })
    }
  }
  async function checkForm(name) {
    await page.waitForFunction(() => window.transitionFinished !== undefined)
    await page.evaluate(() => window.transitionFinished)
    assert.ok(await page.getByLabel("Name the bot").evaluate(el=>el===document.activeElement))
    await panel(name,async () => {
      assert.ok((await page.locator("#preview").boundingBox()).width>=90)
      const save = await page.getByRole("button",{name:"Save bot"}).boundingBox()
      assert.ok(save.y>=0 && save.y+save.height<=page.viewportSize().height)
    })
    for (const [i,text] of ["Nommer le bot","URL du webhook"].entries()) {
      const translate = page.getByLabel("Translate").nth(i)
      await translate.click()
      await page.getByText(text,{exact:true}).waitFor()
      await translate.click()
    }
  }
  await page.addInitScript(() => {
    addEventListener("pagereveal", event => {
      window.transitionFinished = event.viewTransition?.finished ?? true
      window.transitionReady = event.viewTransition?.ready.then(() => true, () => false) ?? false
    })
  })
  for (const reducedMotion of ["reduce", "no-preference"]) {
    await page.emulateMedia({reducedMotion})
    await page.goto(url+"/account/edit")
    const bots = page.getByRole("link",{name:"Chat bots"})
    assert.equal(await transitionName(bots), "chat-bots")
    await bots.click()
    await page.waitForURL(url+"/account/bots")
    assert.equal(await transitionName(page.locator(".panel")), "chat-bots")
    await page.waitForFunction(() => window.transitionReady !== undefined)
    assert.equal(await page.evaluate(() => window.transitionReady), reducedMotion === "no-preference")
  }
  await click("Add a chat bot")
  await checkForm("bot-new")
  await page.getByLabel("Name the bot").fill("Invalid")
  await page.locator("input[type=file]").setInputFiles({name:"bad.png",mimeType:"image/png",buffer:Buffer.from("bad")})
  await click("Save bot")
  await page.getByRole("alert").filter({hasText:"Avatar is too large"}).waitFor()
  assert.equal(page.url(),url+"/account/bots/new")
  assert.equal(await page.locator("input[type=file]").inputValue(),"")
  await page.getByLabel("Name the bot").fill("Bender")
  await page.getByLabel("Webhook URL").fill(worker+"/chat")
  await click("Save bot")
  const first = await command.inputValue()
  assert.match(first,/\/rooms\/1\/3-\w+\/messages$/)
  // Read the four commands from the page. Never run page text in a shell.
  const commands = await page.locator(".bot fieldset").first().locator("input").evaluateAll(items=>items.map(x=>x.value))
  assert.equal(commands.length,4)
  for (const line of commands) {
    const parts = line.match(/^curl (?:-H '(Authorization: Bearer [A-Za-z0-9-]+)' )?(-d 'Hello!'|-F "attachment=@\/path\/to\/file") (\S+)$/)
    assert.ok(parts)
    const [,auth,data,target] = parts
    assert.equal(new URL(target).origin,url)
    const args = ["-q","--noproxy","*","--silent","--max-time","5","--write-out","%{http_code}"]
    if (auth) args.push("-H",auth)
    if (data.startsWith("-d")) args.push("-d","Hello!")
    else args.push("-F","attachment=@assets/campfire-icon.png")
    assert.equal(execFileSync("curl",[...args,target],{encoding:"utf8"}),"201")
  }
  const history = await context.request.get(first.split(" ").at(-1))
  assert.equal(history.status(),200)
  assert.equal(history.headers()["x-total-count"],"4")
  assert.deepEqual((await history.json()).map(p=>p.body.plain_text).sort(),
    ["Hello!","Hello!","campfire-icon.png","campfire-icon.png"])
  const room = await context.newPage()
  room.setDefaultTimeout(5000)
  await room.goto(url+"/rooms/1")
  assert.equal(await room.locator('article[data-creator="3"]').count(),4)
  const message = (await history.json())[0]
  const endpoint = first.split(" ").at(-1)+"/"+message.id
  const article = room.locator("#message_"+message.id)
  await room.waitForSelector("[data-connected]", {state:"attached",timeout:5000})
  const boosted = await context.request.post(endpoint+"/boosts",{data:"👀"})
  assert.equal(boosted.status(),201)
  const boostID = (await boosted.json()).id
  const badge = article.locator("#boost_"+boostID)
  await badge.waitFor({timeout:5000})
  const addBoost = article.getByRole("link",{name:"Add a boost"})
  await addBoost.click()
  const draft = article.getByRole("combobox",{name:"Add a boost"})
  await draft.fill("Still typing")
  assert.equal((await context.request.delete(endpoint+"/boosts/"+boostID)).status(),204)
  await badge.waitFor({state:"detached",timeout:5000})
  assert.equal(await draft.inputValue(),"Still typing")
  await draft.press("Escape")
  await draft.waitFor({state:"detached"})
  assert.equal(await addBoost.count(),0)

  // A connected write needs only a receipt. A write started offline
  // can still deliver a stale list after the room has reconnected.
  const frame = article.locator("turbo-frame[data-boosts]")
  const newer = article.locator(".boost-content").filter({hasText:"Later"})
  const mine = article.locator(".boost-content").filter({hasText:"👍"})
  for (const reconnect of [true,false]) {
    const status = reconnect ? 200 : 204
    if (reconnect) await cableConnection(room,"disconnect")
    await article.getByRole("button",{name:"Message options"}).click()
    let laterID
    await delayedFrame(frame, "**/boosts", article.getByRole("button",{name:"Thumbs up"}), async () => {
      if (reconnect) await cableConnection(room,"connect")
      await mine.waitFor()
      const response = await context.request.post(endpoint+"/boosts",{data:"Later"})
      assert.equal(response.status(),201)
      laterID = (await response.json()).id
      await newer.waitFor()
    },status)
    assert.equal(await newer.count(),1)
    await addBoost.click()
    await draft.fill("Another idea")
    if (reconnect) await cableConnection(room,"disconnect")
    await mine.click()
    const remove = article.getByRole("button",{name:"Delete this boost"})
    const action = await remove.evaluate(button => button.form.action)
    await delayedFrame(frame, action, remove, async () => {
      if (reconnect) await cableConnection(room,"connect")
      await mine.waitFor({state:"detached"})
      assert.equal((await context.request.delete(endpoint+"/boosts/"+laterID)).status(),204)
      await newer.waitFor({state:"detached"})
    },status)
    assert.equal(await article.locator(".boost").count(),0)
    assert.equal(await draft.inputValue(),"Another idea")
    if (reconnect) {
      await draft.press("Escape")
      await draft.waitFor({state:"detached"})
    }
  }
  await delayedFrame(frame, "**/boosts", article.getByRole("button",{name:"Submit"}), async () => {
    await article.locator(".boost-content").filter({hasText:"Another idea"}).waitFor()
    await draft.fill("Next thought")
  },204)
  assert.equal(await draft.inputValue(),"Next thought")
  await draft.press("Escape")
  await draft.waitFor({state:"detached"})
  // Without a subscription the form response must still refresh the list.
  await cableConnection(room,"disconnect")
  await article.locator(".boost-content").click()
  await article.getByRole("button",{name:"Delete this boost"}).click()
  await article.locator(".boost").waitFor({state:"detached"})
  await cableConnection(room,"connect")
  assert.equal(await article.locator(".boost").count(),0)
  const editPost = await context.request.patch(endpoint,{data:"Deployed 🚀!"})
  assert.equal(editPost.status(),200)
  assert.equal((await editPost.json()).body.plain_text,"Deployed 🚀!")
  await article.getByText("Deployed 🚀!",{exact:true}).waitFor({timeout:5000})
  assert.equal((await context.request.delete(endpoint)).status(),204)
  await article.waitFor({state:"detached",timeout:5000})
  const field = room.locator("#composer [contenteditable=true]")
  await field.pressSequentially("Status @Ben")
  await room.locator(".lexxy-prompt-menu__item").filter({hasText:"Bender"}).waitFor()
  await field.press("Tab")
  await field.locator(".mention").waitFor()
  const sent = room.waitForResponse(r=>r.url()===url+"/rooms/1/messages" && r.request().method()==="POST")
  await field.press("Enter")
  assert.ok((await sent).ok())
  assert.equal((await context.request.post(worker+"/poll")).status(),200)
  const reply = room.locator('article[data-creator="3"]').filter({hasText:"Ready for deployment"})
  await reply.getByRole("link",{name:"Profile of Bender"}).click()
  const profile = url+"/users/3"
  await room.waitForURL(profile)
  assert.equal(await room.locator("fieldset, a[href^='mailto:'], form[action*='/ban']").count(),0)
  const ping = room.getByRole("button",{name:"Message Bender"})
  await ping.click()
  await room.locator("#composer").waitFor()
  assert.match(room.url(),/\/rooms\/\d+$/)
  assert.notEqual(room.url(),url+"/rooms/1")
  await room.getByRole("link",{name:"Settings for this Ping"}).click()
  await room.locator(".member strong").waitFor()
  assert.deepEqual(await room.locator(".member strong").allTextContents(),["Bender"])
  await room.close()
  const avatar = page.locator(".bot header .avatar img")
  await panel("bots",async colorScheme => {
    assert.equal(await avatar.evaluate(img=>getComputedStyle(img).borderRadius),"50%")
    const icon = page.locator(".add img").first()
    assert.equal(await icon.evaluate(img => getComputedStyle(img).filter),colorScheme==="dark" ? "invert(0)" : "invert(1)")
  })
  await page.locator(".bot button").first().click()
  await page.getByText("Copied",{exact:true}).waitFor()
  assert.equal(await page.evaluate(()=>navigator.clipboard.readText()),first)
  const otherCommand = page.locator(".bot fieldset").first().locator("[data-copy-field]").last()
  await otherCommand.getByRole("button",{name:/^Copy /}).click()
  await otherCommand.getByText("Copied",{exact:true}).waitFor()
  assert.equal(await page.evaluate(()=>navigator.clipboard.readText()),commands.at(-1))
  await edit()
  await checkForm("bot-edit")
  assert.equal(await page.getByLabel("Webhook URL").inputValue(),worker+"/chat")
  const icon = await (await context.request.get(url+"/assets/campfire-icon.png")).body()
  await page.locator("input[type=file]").setInputFiles({name:"bot.png",mimeType:"image/png",buffer:icon})
  await page.waitForFunction(() => document.querySelector("#preview").src.startsWith("blob:") && document.querySelector("#preview").naturalWidth > 0)
  await page.getByLabel("Webhook URL").fill("")
  await click("Save bot")
  assert.equal(await command.inputValue(),first)
  assert.match(await avatar.getAttribute("src"),/\?v=p/)
  await edit()
  assert.equal(await page.getByLabel("Webhook URL").inputValue(),"")
  page.once("dialog",d=>d.dismiss())
  await reset()
  assert.ok(page.url().endsWith("/3/edit"))
  page.once("dialog",d=>d.accept())
  await reset()
  assert.notEqual(await command.inputValue(),first)
  await edit()
  page.once("dialog",d=>d.accept())
  await click("Delete this chat bot")
  await page.waitForURL(url+"/account/bots")
  assert.equal(await page.locator(".bot").count(),0)
  await page.goto(profile)
  await page.getByText("Bender is no longer on this account").waitFor()
  assert.equal(await page.locator("section.panel form, fieldset, a[href^='mailto:']").count(),0)
} finally {
  await browser.close()
}
