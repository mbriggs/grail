import {readSite} from "./reading.mjs"
import assert from "node:assert/strict"
import {createRequire} from "node:module"
import {createHash} from "node:crypto"
import {spawn, execFileSync} from "node:child_process"
import {setTimeout as delay} from "node:timers/promises"
import {readdirSync, mkdirSync, rmSync, readFileSync, writeFileSync} from "node:fs"
import {tmpdir} from "node:os"
import {join, resolve} from "node:path"
import {once} from "node:events"
import {createInterface} from "node:readline"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
let origin
const root = resolve("../../..")
const workspace = join(tmpdir(), "grail-tutorial-"+createHash("sha256").update(root).digest("hex").slice(0,16))
const shop = join(workspace,"shop")
const pgshop = join(workspace,"pgshop")
function run(cwd,script) {
  execFileSync("sh", ["-ec",script], {cwd,stdio:"inherit"})
}

async function tutorial(page) {
  await page.goto(origin)
  await page.getByRole("link",{name:/Build your first app/}).click()
  await page.waitForURL("**/guides/getting-started")
  await page.locator("#search").waitFor()
  await page.keyboard.press("/")
  const search = page.getByRole("searchbox")
  await search.fill("negative")
  await page.getByRole("link",{name:/Reject invalid stock counts.*Choose who owns/}).waitFor()
  await search.fill("flag low")
  await page.getByRole("link",{name:/Getting started.*Flag low stock/}).waitFor()
  await search.press("Enter")
  await page.waitForURL("**/getting-started#low-stock")
  assert.equal(await page.locator("dialog").isVisible(),false)
  await page.getByRole("button",{name:"Dark mode"}).click()
  await page.reload()
  assert.equal(await page.locator("html").getAttribute("data-theme"),"dark")
  const copy=page.getByRole("button",{name:"Copy",exact:true}).first()
  await copy.click()
  await page.getByRole("button",{name:"Copied"}).waitFor()
  const blocks=await page.locator("article pre code").allTextContents()
  assert.equal(await page.evaluate(()=>navigator.clipboard.readText()),blocks[0])
  assert.equal(blocks.length,7)
  const [,create,generate,prepare,serve,edit,verify]=blocks
  // Use the current checkout and isolate only the destination directory.
  run(root,create.replaceAll(" ../shop",' "$SHOP"'))
  run(shop,generate+prepare)
  await withShop(serve,async products => {
    await page.goto(products)
    await page.getByText("New Product").click()
    await page.getByLabel("Name").fill("Enamel mug")
    await page.getByLabel(/Inventory count/i).fill("3")
    await page.getByText("Save Product").click()
    await page.getByText("Enamel mug").waitFor()
    const path=join(shop,"web/views/products/show.html.grail")
    writeFileSync(path,readFileSync(path,"utf8").replace("</dl>","</dl>\n"+edit))
    await page.reload()
    await page.getByText(/Low stock/).waitFor()
    await page.getByText("Edit Product").click()
    await page.getByLabel(/Inventory count/i).fill("5")
    await page.getByText("Save Product").click()
    await page.getByText("5",{exact:true}).waitFor()
    assert.equal(await page.getByText(/Low stock/).count(),0)
  })
  await checkValidation(page,serve)
  run(shop,verify)
  await page.goto(origin+"/guides/queries")
  const [index, low, lowTest, runLow] = await page.locator("article pre code").allTextContents()
  const controller = readFileSync(join(shop,"web/controllers/products_controller.go"),"utf8")
  assert.ok(controller.includes(index.trim()),"Index no longer matches the generated controller")
  writeFileSync(join(shop,"domain/low.go"),low)
  writeFileSync(join(shop,"domain/low_test.go"),lowTest)
  run(shop,runLow)
  await page.goto(origin+"/guides/migrations")
  const [migration, apply, postgres] = await page.locator("article pre code").allTextContents()
  run(shop,migration+apply)
  assert.match(readFileSync(join(shop,"domain/records.gen.go"),"utf8"),/Shelf\s+\*string/)
  if (process.env.GRAIL_TEST_URL) {
    assert.ok(process.env.GUIDE_DEV_URL && process.env.GUIDE_TEST_URL)
    process.env.PGSHOP=pgshop
    const script=postgres.replaceAll(" ../pgshop",' "$PGSHOP"')
      .replace("postgres:///pgshop_development",'"$GUIDE_DEV_URL"')
      .replace("postgres:///pgshop_test",'"$GUIDE_TEST_URL"')
    assert.ok(!script.includes("postgres:///"))
    run(root,script)
  }
  await page.goto(origin+"/guides/templates")
  const partial = await page.locator("article pre code").last().textContent()
  await checkSessions(page,serve)
  const password=await checkPasswordMail(page)
  await checkPortrait(page,serve,password)
  await page.goto(origin+"/guides/restocks")
  const [sale,saleTest,runSale]=await page.locator("article pre code").allTextContents()
  writeFileSync(join(shop,"domain/sale.go"),sale)
  writeFileSync(join(shop,"domain/sale_test.go"),saleTest)
  run(shop,runSale)
  assert.ok(readFileSync(join(shop,"web/views/products/new.html.grail"),"utf8").includes(partial.trim()))
}

try {
  mkdirSync(workspace,{mode:0o700})
  try {
    execFileSync("go",["build","-o",join(workspace,"guides"),".."],{stdio:"inherit"})
    await withServer("exec ./guides",async address=>{
      origin=address
      await readSite(browser,origin)
      const page=await browser.newPage({colorScheme:"light",permissions:["clipboard-write","clipboard-read"]})
      page.setDefaultTimeout(6000)
      process.env.SHOP=shop
      await tutorial(page)
    },workspace,{...process.env,GRAIL_RELOAD_VIEWS:"0",GRAIL_ENV:"production"})
  } finally {rmSync(workspace,{recursive:true})}
} finally {await browser.close()}

function withShop(serve,visit,cwd=shop,env=process.env,setup="") {
  return withServer(setup+"exec "+serve,address=>visit(address+"/products"),cwd,env)
}

async function withServer(script,visit,cwd,env) {
  const server=spawn("sh",["-ec",script],{cwd,env,stdio:["ignore","inherit","pipe"]})
  try {
    const lines=createInterface({input:server.stderr})
    const [line]=await once(lines,"line",{signal:AbortSignal.timeout(60000)})
    const address=line.match(/127\.0\.0\.1:\d+/)
    assert.ok(address,line)
    await visit("http://"+address[0])
  } finally {
    if (server.exitCode===null) {
      const done=once(server,"close")
      server.kill("SIGINT")
      await done
    }
  }
}

async function checkValidation(page,serve) {
  await page.goto(origin+"/guides/forms")
  const validate=await page.locator("article pre code").textContent()
  const file=join(shop,"domain/product.go")
  const source=readFileSync(file,"utf8")
  const updated=source.replace(/func \(in ProductInput\) Validate[^]*?\n}/,validate)
  assert.notEqual(updated,source)
  writeFileSync(file,updated)
  await withShop(serve,async products => {
    await page.goto(products)
    await page.getByText("Enamel mug").click()
    await page.getByText("Edit Product").click()
    await page.getByLabel("Name").fill("New name")
    await page.getByLabel(/Inventory count/i).fill("-1")
    const response=page.waitForResponse(r=>r.request().method()==="POST")
    await page.getByText("Save Product").click()
    assert.equal((await response).status(),422)
    await page.getByText("Enter zero or more.").waitFor()
    assert.equal(await page.getByLabel("Name").inputValue(),"New name")
    assert.equal(await page.getByLabel(/Inventory count/i).inputValue(),"-1")
    await page.goto(products)
    await page.getByText("Enamel mug").click()
    await page.getByText("5",{exact:true}).waitFor()
  })
}

async function checkSessions(page,serve) {
  await page.goto(origin+"/guides/authentication")
  const [install,preparePG,tests,createUser,filters]=await page.locator("article pre code").allTextContents()
  const password="shop test passphrase"
  async function signIn() {
    await page.getByLabel("Email address").fill("seller@example.org")
    await page.getByLabel("Password").fill(password)
    await page.getByRole("button",{name:"Sign in"}).click()
  }
  function prepare(cwd,env) {
    execFileSync("sh",["-ec",install+(env.GRAIL_APP_TEST_URL ? preparePG : "")+tests],{cwd,env,stdio:"inherit"})
    execFileSync("sh",["-ec",createUser],{cwd,env,input:password+"\n"})
  }
  prepare(shop,process.env)
  if (process.env.GRAIL_TEST_URL) {
    const env={...process.env,DATABASE_URL:process.env.GUIDE_DEV_URL,
      GRAIL_APP_TEST_URL:process.env.GUIDE_TEST_URL}
    prepare(pgshop,env)
    await withShop(serve,async products=>{
      await page.goto(products)
      await signIn()
      await page.getByText("New Product").waitFor()
    },pgshop,env)
  }
  await withShop(serve,async products=>{
    await page.goto(products)
    await page.getByLabel("Email address").waitFor()
    assert.equal(new URL(page.url()).pathname,"/session/new")
  })
  const file=join(shop,"web/controllers/products_controller.go")
  writeFileSync(file,readFileSync(file,"utf8")+"\n"+filters)
  await withShop(serve,async products=>{
    await page.goto(products)
    await page.getByText("Enamel mug").click()
    await page.getByText("Edit Product").click()
    await page.getByLabel("Email address").waitFor()
    assert.equal(new URL(page.url()).pathname,"/session/new")
    await signIn()
    await page.getByLabel(/Inventory count/i).fill("8")
    await page.getByText("Save Product").click()
    await page.getByText("8",{exact:true}).waitFor()
    await page.goto(new URL("/session",products).href)
    await page.getByText("Signed in as seller@example.org").waitFor()
    await page.getByRole("button",{name:"Sign out"}).click()
    await page.getByLabel("Email address").waitFor()
    await page.goto(products)
    await page.getByText("Enamel mug").click()
    await page.getByText("Edit Product").click()
    await page.getByLabel("Email address").waitFor()
  })
}

async function checkPasswordMail(page) {
  await page.goto(origin+"/guides/password-reset")
  const [settings,server]=await page.locator("article pre code").allTextContents()
  const updated="updated shop passphrase"
  const outbox=join(workspace,"mail")
  mkdirSync(outbox,{mode:0o700})
  const config=settings.replace('$(mktemp -d)','$LOCAL_MAIL')
  assert.notEqual(config,settings)
  await withShop(server,async products=>{
    await page.goto(new URL("/session/new",products).href)
    await page.getByText("Forgot password?").click()
    await page.getByLabel("Email address").fill("seller@example.org")
    await page.getByRole("button",{name:"Send reset link"}).click()
    await page.getByRole("status").waitFor()
    const timeout=AbortSignal.timeout(15000)
    let name
    while (!(name=readdirSync(outbox).find(file=>file.endsWith(".eml")))) {
      await delay(50,null,{signal:timeout})
    }
    // The generated text and HTML parts use quoted-printable soft line breaks.
    const mail=readFileSync(join(outbox,name),"utf8").replaceAll("=\r\n","")
    const links=mail.match(/https:\/\/shop\.example\.org\/passwords\/[\w-]+\/edit/g)
    assert.ok(links?.length===2 && links[0]===links[1],"expected matching reset links in both parts")
    const local=new URL(new URL(links[0]).pathname,products).href
    await page.goto(local)
    await page.getByLabel("New password").fill(updated)
    await page.getByLabel("Confirm password").fill(updated)
    await page.getByRole("button",{name:"Update password"}).click()
    await page.getByLabel("Email address").fill("seller@example.org")
    await page.getByLabel("Password").fill(updated)
    await page.getByRole("button",{name:"Sign in"}).click()
    await page.getByText("Signed in as seller@example.org").waitFor()
    await page.goto(local)
    await page.getByText(/Request a new link/).waitFor()
  },shop,{...process.env,LOCAL_MAIL:outbox},config)
  return updated
}

async function checkPortrait(page,serve,password) {
  await page.goto(origin+"/guides/portrait")
  const [migrate,store,controller,route,limits,form,check]=await page.locator("article pre code").allTextContents()
  run(shop,migrate)
  for (const [dir,name,body] of [["photos","store.go",store],["web/controllers/users","portrait_controller.go",controller]]) {
    mkdirSync(join(shop,dir))
    writeFileSync(join(shop,dir,name),body)
  }
  const routes=join(shop,"web/routes.go")
  writeFileSync(routes,readFileSync(routes,"utf8")
    .replace("import (",'import (\n"example.com/shop/photos"\n"example.com/shop/web/controllers/users"')
    .replace("// grail:resources",route+"\n// grail:resources")
    .replace("web.FormProtection{SessionCookie: controllers.SessionCookie}",limits.trim()))
  const show=join(shop,"web/views/session/show.html.grail")
  writeFileSync(show,readFileSync(show,"utf8")+"\n"+form)
  assert.ok(check.endsWith(serve))
  run(shop,check.slice(0,-serve.length))
  await withShop(serve,async products=>{
    await page.goto(new URL("/session/new",products).href)
    await page.getByLabel("Email address").fill("seller@example.org")
    await page.getByLabel("Password").fill(password)
    await page.getByRole("button",{name:"Sign in"}).click()
    const upload=page.getByLabel("Portrait")
    await upload.waitFor()
    const buffer=await page.screenshot({type:"png"})
    await upload.setInputFiles({name:"portrait.png",mimeType:"image/png",buffer})
    await page.getByRole("button",{name:"Upload"}).click()
    const download=page.waitForEvent("download")
    await page.getByRole("link",{name:"Download"}).click()
    assert.deepEqual(readFileSync(await (await download).path()),buffer)
    const preview=await page.goto(new URL("/portrait?small",products).href)
    assert.equal(preview.headers()["content-type"],"image/png")
    assert.ok(await page.locator("img").evaluate(img=>img.naturalWidth>0 && img.naturalWidth<=256))
  })
}
