import assert from "node:assert/strict"
import {pick, tools} from "./tools.mjs"

export async function check(app,{chapter,run,browser,withServer}) {
  const {sh,read,write,edit}=tools(app,run)
  const code=pick(chapter("assets",9))
  const index="web/views/posts/index.html.grail", layout="web/views/layouts/application.html.grail", edit_="web/views/posts/new.html.grail"
  sh("cd web/assets && printf x > heron.jpg && printf x > icon.png && printf x > lake.mp4 && printf x > price-list.pdf && mkdir vendor")
  write("web/assets/vendor/confetti.js","export default ()=>'pop'\n")
  const files=code("FaviconLinkTag(").split("\n").filter(line=>!line.includes("StylesheetLinkTag")).join("\n")
  write(index,files+read(index))
  assert.ok(read(layout).includes(code("StylesheetLinkTag(").split("\n")[0]))
  assert.ok(read("web/assets/application.js").includes(code("Turbo.session.drive")))
  edit("web/importmap.go","web.Pins{\n","web.Pins{\n"+code("web.Pins{").split("\n")[2]+"\n")
  sh("grail generate stimulus counter")
  const load=code("await import(").replace("confetti.js","fireworks.js")
  write("web/assets/vendor/fireworks.js",read("web/assets/vendor/confetti.js"))
  write("web/assets/application.js",read("web/assets/application.js")+"\nwindow.celebrate=async()=>{\n"+load+"return "+load.match(/default: (\w+)|const (\w+)/).slice(1).find(Boolean)+"()\n}\n")
  write("web/assets/controllers/counter_controller.js",code("static targets"))
  write(edit_,read(edit_).replace("{{ f.Rows() }}",()=>'{{ f.Errors() }}{{ f.Row("title") }}\n'+code('data-controller="counter"')))
  const policy=code("js.stripe.com").trim().replace(/,$/,"")
  const scripts=read("web/routes.go").match(/Scripts: &web\.ScriptPolicy\{.*?\}, Importmap: app\.Importmap\}/)
  assert.ok(scripts,"the script policy")
  sh("gofmt -w web && grail lint")

  await withServer("exec grail server",async (address,nextBuild)=>{
    const context=await browser.newContext(), tab=await context.newPage()
    tab.setDefaultTimeout(10000)
    await tab.goto(address+"/session/new")
    await tab.getByLabel("Email address").fill("ada@example.org")
    await tab.getByLabel("Password").fill("a long password")
    await tab.getByRole("button",{name:"Sign in"}).click()
    await tab.getByLabel("Email address").waitFor({state:"detached"})
    await tab.goto(address+"/posts/new")
    await tab.getByText("200 characters left").waitFor()
    await tab.getByLabel("Body").fill("Herons")
    await tab.getByText("194 characters left").waitFor()

    // Both names of a file, and a module by its plain address
    const sheet=await tab.locator('link[rel="stylesheet"]').first().getAttribute("href")
    assert.match(sheet,/^\/assets\/app-[a-f0-9]+\.css$/)
    for (const [url,policy] of [[sheet,/max-age=31536000, immutable/],["/assets/app.css",/no-cache/]]) assert.match((await context.request.get(address+url)).headers()["cache-control"],policy)
    // A pinned file comes early, and another when it's asked for.
    const loaded=name=>tab.evaluate(name=>performance.getEntriesByType("resource").some(e=>new RegExp("vendor/"+name+"-[a-f0-9]+\\.js").test(e.name)),name)
    assert.equal(await loaded("confetti"),true)
    assert.equal(await loaded("fireworks"),false)
    assert.equal(await tab.evaluate(()=>window.celebrate()),"pop")
    assert.equal(await loaded("fireworks"),true)
    const page=await (await context.request.get(address+"/posts")).text()
    for (const name of ["heron-","icon-","lake-","price-list-"]) assert.ok(page.includes("/assets/"+name),name)

    // The policy refuses inline code and lets in a listed site.
    assert.equal(await tab.evaluate(()=>{ const s=document.createElement("script"); s.textContent="window.ran=true"; document.head.append(s); return !!window.ran }),false)
    edit("web/routes.go",scripts[0],policy)
    await nextBuild()
    assert.match((await context.request.get(address+"/posts/new")).headers()["content-security-policy"],/https:\/\/js\.stripe\.com\/v3\//)
    await context.close()
  },app,process.env,{detached:true})
}
