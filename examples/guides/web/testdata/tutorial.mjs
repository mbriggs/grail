import {readSite} from "./reading.mjs"
import {finishBlog} from "./blog.mjs"
import assert from "node:assert/strict"
import {privateClipboard} from "../../../../internal/testcases/clipboard.mjs"
import {launchBrowser} from "../../../../internal/testcases/browser.mjs"
import {spawn, spawnSync, execFileSync} from "node:child_process"
import {setTimeout as delay} from "node:timers/promises"
import {cpSync, readdirSync, mkdirSync, rmSync, readFileSync, writeFileSync} from "node:fs"
import {join, resolve} from "node:path"
import {on, once} from "node:events"
import {createInterface} from "node:readline"

const browser = await launchBrowser("chromium")
let origin, examples

// Adding a fenced example also requires adding a check for it.
function chapter(slug,count) {
  const path="/guides/"+slug
  const blocks=examples.get(path)
  assert.equal(blocks?.length,count,path+" code blocks")
  examples.delete(path)
  return blocks
}

const root = resolve("../../..")
const workspace = process.env.GUIDE_WORKSPACE
const shop = join(workspace,"shop")
const pgshop = join(workspace,"pgshop")
const shops = process.env.GRAIL_TEST_URL ? [shop,pgshop] : [shop]
const sellerPassword = "shop test passphrase"

function shopEnv(app) {
  if (app!==pgshop) return process.env
  return {...process.env,DATABASE_URL:process.env.GUIDE_DEV_URL,GRAIL_APP_TEST_URL:process.env.GUIDE_TEST_URL}
}

function run(cwd,script,env=process.env) {
  const output=execFileSync("sh", ["-ec",script], {cwd,env,encoding:"utf8",stdio:["ignore","pipe","inherit"]})
  process.stdout.write(output)
  // A misspelled -run filter or a skipped test can still exit successfully.
  for (const [,name] of script.matchAll(/-run '\^(Test\w+)\$'/g)) {
    assert.ok(output.includes("--- PASS: "+name+" ("),name+" did not pass")
  }
  return output
}

// Run the reader's test, make the suggested edit and check the reason for failure.
function checkTestEdit(app,path,[source,command],edit,expected) {
  const file=join(app,path)
  const env=shopEnv(app)
  writeFileSync(file,source)
  run(app,command,env)
  const changed=edit(source)
  assert.notEqual(changed,source,path)
  writeFileSync(file,changed)
  try {
    const result=spawnSync("sh",["-ec",command],{cwd:app,env,encoding:"utf8"})
    assert.equal(result.status,1,result.stderr)
    assert.match(result.stdout,expected)
  } finally {
    writeFileSync(file,source)
  }
}

function checkAssets() {
  const [embed,load,mount,tag,inspect]=chapter("assets",5)
  const source=readFileSync("routes.go","utf8").replaceAll("\n\t","\n")
  for (const snippet of [embed,load,mount]) {
    assert.ok(source.includes(snippet.trim()),snippet)
  }
  assert.ok(readFileSync("views/layouts/site.html.grail","utf8").includes(tag.trim()))
  return inspect
}

async function checkCachePolicy(page,products,inspect) {
  await page.goto(products)
  const lines=[]
  const record=m=>{if (m.type()==="log") lines.push(m.text())}
  page.on("console",record)
  await page.evaluate("(async()=>{"+inspect+"})()")
  page.off("console",record)
  assert.equal(lines.length,2)
  assert.match(lines[0],/\/assets\/app-[a-f0-9]{24}\.css public, max-age=31536000, immutable$/)
  assert.equal(lines[1],new URL("/assets/app.css",products)+" public, no-cache")
}

async function tutorial(page) {
  const inspect=checkAssets()
  await page.goto(origin)
  await page.getByRole("link",{name:"Build a blog",exact:true}).click()
  await page.waitForURL("**/guides/getting-started")
  await buildBlog(page)
  await page.locator("#search").waitFor()
  await page.keyboard.press("/")
  const search = page.getByRole("searchbox")
  await search.fill("negative")
  await page.getByRole("link",{name:/Reject invalid stock counts.*Choose who owns/}).waitFor()
  await search.fill("flag low")
  await page.getByRole("link",{name:/Build a stock tracker.*Flag low stock/}).waitFor()
  await search.press("Enter")
  await page.waitForURL("**/shop#low-stock")
  assert.equal(await page.locator("dialog").isVisible(),false)
  await page.getByRole("button",{name:"Dark mode"}).click()
  await page.reload()
  assert.equal(await page.locator("html").getAttribute("data-theme"),"dark")
  const copy=page.getByRole("button",{name:"Copy",exact:true}).first()
  await copy.click()
  await page.getByRole("button",{name:"Copied"}).waitFor()
  const blocks=chapter("shop",7)
  assert.equal(await page.evaluate(()=>navigator.clipboard.readText()),blocks[0])
  assert.equal(blocks[0].trim(),"git clone https://github.com/mbriggs/grail.git\ncd grail")
  const [,create,generate,prepare,serve,edit,verify]=blocks
  const template = page.locator("#low-stock ~ .codebar").first()
  await template.getByRole("button",{name:"Copy",exact:true}).click()
  await template.getByRole("button",{name:"Copied"}).waitFor()
  assert.equal(await page.evaluate(()=>navigator.clipboard.readText()),edit)
  // Use the current checkout and isolate only the destination directory.
  run(root,create.replaceAll(" ../shop",' "$SHOP"'))
  run(shop,generate+prepare)
  await withShop(serve,async products => {
    await firstDelivery(page,products,shop,edit)
    await raiseStock(page)
    await checkLayout(page,products)
    await checkCachePolicy(page,products,inspect)
  })
  await checkRoutes(page,serve)
  const [validate,layout,scan,readScan,runScan,modelImport,translate,...choice]=chapter("forms",10)
  await checkValidation(page,serve,validate,layout,modelImport,translate)
  run(shop,verify)
  const [migration,apply,field,moveShelf,assertShelf,testShelf,parcels,rates,postgres]=chapter("migrations",9)
  const [single,assertions,rule,clients,testClients,all,heading,headingScript,testHeading,guest,testGuest]=chapter("testing",11)
  const blog=join(workspace,"blog")
  mkdirSync(join(blog,"web/testdata"),{recursive:true})
  writeFileSync(join(blog,"web/testdata/heading.mjs"),headingScript)
  const article=join(blog,"web/views/posts/show.html.grail")
  const markup=readFileSync(article,"utf8")
  const flat=markup.replace(/<h2>(.*?)<\/h2>/,"<p>$1</p>")
  assert.notEqual(flat,markup)
  writeFileSync(join(blog,"web/post_browser_test.go"),heading)
  run(blog,testHeading)
  writeFileSync(article,flat)
  const failed=spawnSync("sh",["-ec",testHeading],{cwd:blog,encoding:"utf8"})
  writeFileSync(article,markup)
  assert.notEqual(failed.status,0)
  assert.match(failed.stdout,/heading.*The herons are back/)
  checkGuestEdit(join(workspace,"blog"),guest,testGuest)
  for (const [script,state] of [[migration,"down"],[apply,"up"]]) {
    const output=execFileSync("sh",["-ec",script],{cwd:shop,encoding:"utf8"})
    assert.ok(output.split("\n").some(line=>line.startsWith(state+" ") && line.endsWith("_add_shelf_to_products.sql")),output)
  }
  assert.match(readFileSync(join(shop,"domain/records.gen.go"),"utf8"),/Shelf\s+\*string/)
  await withShop(serve,async (products,nextBuild)=>{
    await page.goto(products)
    await page.getByText("Enamel mug").click()
    await page.getByText("5",{exact:true}).waitFor()
    await page.getByText("Edit product").click()
    await page.getByLabel("Name").waitFor()
    assert.equal(await page.getByLabel(/shelf/i).count(),0)
    const edit=new URL(page.url()).pathname
    const model=join(shop,"domain/product/input.go")
    const change=readFileSync(model,"utf8")
      .replace("type Input struct {",line=>line+"\n"+field)
      .replace("row.InventoryCount = in.InventoryCount",line=>line+"\n"+moveShelf)
    for (const part of [field,moveShelf]) assert.ok(change.includes(part),part)
    writeFileSync(model,change)
    const address=await nextBuild()
    await page.goto(address+"/new")
    const shelf=page.getByLabel("Shelf",{exact:true})
    assert.equal(await shelf.getAttribute("name"),"product[shelf]")
    await page.goto(new URL(edit,address).href)
    for (const value of ["A7",""]) {
      await shelf.fill(value)
      await page.getByText("Save product").click()
      await page.getByText("Edit product").click()
      assert.equal(await shelf.inputValue(),value)
    }
  })
  checkShelf(moveShelf,assertShelf,testShelf)
  if (process.env.GRAIL_TEST_URL) {
    assert.ok(process.env.GUIDE_DEV_URL && process.env.GUIDE_TEST_URL)
    process.env.PGSHOP=pgshop
    const script=postgres.replaceAll(" ../pgshop",' "$PGSHOP"')
      .replace("postgres:///pgshop_development",'"$GUIDE_DEV_URL"')
      .replace("postgres:///pgshop_test",'"$GUIDE_TEST_URL"')
    assert.ok(!script.includes("postgres:///"))
    run(root,script)
  }
  await checkQuestions(create,generate,serve)
  await checkPostgresRestore(page,edit)
  if (process.env.GRAIL_TEST_URL) run(pgshop,verify,shopEnv(pgshop))
  const [version,upgrade]=chapter("upgrades",2)
  for (const app of shops) {
    const env=shopEnv(app)
    const module=execFileSync("sh",["-ec",version],{cwd:app,env,encoding:"utf8"})
    assert.ok(module.trim().endsWith("=> "+root),module)
    run(app,upgrade,env)
    run(app,"go doc github.com/mbriggs/grail/web.Controller >/dev/null",env)
  }
  const lag=chapter("replicas",2)
  for (const app of shops) {
    const env=shopEnv(app)
    run(app,parcels,env)
    checkTestEdit(app,"domain/replica_test.go",lag,
      s=>s.replace("Parcels.Find(ctx, writer, shown.ID)","Parcels.Find(ctx, replica, shown.ID)"),
      /reload: depot "West"/)
    checkScanner(app,scan,readScan,runScan)
    run(app,rates,env)
    checkRateClients(app,clients,testClients)
    await withServer("exec "+serve,async origin=>{
      await checkParcels(page,origin)
      await checkRates(page,origin)
    },app,env)
  }
  checkProducts()
  checkReviews()
  checkStockView()
  const [batch,runBatch,...locking]=chapter("transactions",7)
  checkChoice(generate,locking,choice)
  for (const app of shops) {
    writeFileSync(join(app,"domain/import_test.go"),batch)
    run(app,runBatch,shopEnv(app))
  }
  const [name,partial]=await checkFrames(page,serve)
  const [card,verifyCard]=chapter("cards",2)
  writeFileSync(join(shop,"web/card_test.go"),card)
  run(shop,verifyCard)
  assert.ok(readFileSync(join(shop,"web/views/products/show.html.grail"),"utf8").includes(name.trim()))
  const [installJob,sale,saleTest,runSale,...reviewJob]=chapter("restocks",7)
  run(shop,installJob)
  const jobFiles=()=>readdirSync(join(shop,"db/migrate")).filter(name=>name.endsWith(".job.sql")).sort()
  const installed=jobFiles()
  assert.ok(installed.length)
  const [opening,runOpening,printer,runPrinter]=chapter("warehouses",4)
  writeFileSync(join(shop,"domain/opening_test.go"),opening)
  run(shop,runOpening)
  checkTestEdit(shop,"domain/printer_test.go",[printer,runPrinter],
    code=>code.replace('Group: "printers", ',''),/worked = true, want false/)
  writeFileSync(join(shop,"domain/sale.go"),sale)
  writeFileSync(join(shop,"domain/sale_test.go"),saleTest)
  run(shop,runSale)
  await checkSessions(page,serve)
  assert.deepEqual(jobFiles(),installed)
  checkReviewWorker(reviewJob)
  await checkDeployment(page)
  checkNestedRoutes()
  const password=await checkPasswordMail(page)
  const portrait=chapter("portrait",7)
  const mirror=chapter("portrait-mirror",2)
  const [repair,verifyRepair,sweep,verifySweep]=chapter("portrait-cleanup",4)
  for (const app of shops) {
    await checkPortrait(page,serve,app,app===shop?password:sellerPassword,portrait)
    checkTestEdit(app,"photos/mirror_test.go",mirror,
      code=>code.replace('sha256.Sum256([]byte("blue"))','sha256.Sum256([]byte("gold"))'),
      /stored size or checksum does not match/)
    writeFileSync(join(app,"photos/repair_test.go"),repair)
    run(app,verifyRepair)
  }
  writeFileSync(join(shop,"photos/sweep_test.go"),sweep)
  run(shop,verifySweep)
  const [video,verifyVideo]=chapter("product-video",2)
  writeFileSync(join(shop,"photos/video_test.go"),video)
  run(shop,verifyVideo)
  const [batchTest,verifyBatch]=chapter("batches",2)
  writeFileSync(join(shop,"domain/batch_test.go"),batchTest)
  run(shop,verifyBatch)
  const [retry,runRetry,dispatch,runDispatch]=chapter("recovery",4)
  if (process.env.GRAIL_TEST_URL) {
    writeFileSync(join(pgshop,"domain/dispatch_test.go"),dispatch)
    run(pgshop,runDispatch,shopEnv(pgshop))
  }
  checkTestEdit(shop,"domain/retry_test.go",[retry,runRetry],
    code=>code.replace("Discard(ctx, db, first.ID)","Discard(ctx, db, second.ID)"),/stale discard 1/)
  const [installCable,packing,packingTest,runPacking,subscribe,quiet,wake]=chapter("live-stock",7)
  run(shop,installCable)
  writeFileSync(join(shop,"domain/packing.go"),packing)
  writeFileSync(join(shop,"domain/packing_test.go"),packingTest)
  run(shop,runPacking)
  const localDesk=packingTest.replace("var hub *cable.Hub",subscribe)
    .replace("for range 2",quiet+"\nfor range 2")
    .replace("refresh :=",wake+"\nrefresh :=")
  checkTestEdit(shop,"domain/packing_test.go",[localDesk,runPacking],
    s=>s.replaceAll("mug.ID, hub)","mug.ID, nil)"),/no signal after commit/)
  const [review,runReview,week,runWeek]=chapter("calendar",4)
  const calendar=join(shop,"domain/calendar_test.go")
  writeFileSync(calendar,review)
  run(shop,runReview)
  writeFileSync(calendar,review+"\n"+week)
  run(shop,runWeek)
  assert.ok(readFileSync(join(shop,"web/views/products/new.html.grail"),"utf8").includes(partial.trim()))
  const [quotes,testSQLite,quotePage,testPage,postgresTest,testPG]=chapter("cache",6)
  writeFileSync(join(shop,"domain/quotes_test.go"),quotes)
  run(shop,testSQLite)
  writeFileSync(join(shop,"domain/quote_page_test.go"),quotePage)
  run(shop,testPage)
  const [depots,runDepots]=chapter("cache-operations",2)
  writeFileSync(join(shop,"domain/depots_test.go"),depots)
  run(shop,runDepots)
  if (process.env.GRAIL_TEST_URL) {
    const source=quotes.replace('_ "modernc.org/sqlite"','"os"')
      .replace("github.com/mbriggs/grail/record/sqlite","github.com/mbriggs/grail/record/pg")
      .replace('github.com/mbriggs/grail/testdb','github.com/mbriggs/grail/testdb/pg')
      .replace(/func TestQuotes[^]*?\n}/,postgresTest)
    writeFileSync(join(pgshop,"domain/quotes_test.go"),source)
    run(pgshop,testPG,shopEnv(pgshop))
  }
  const [mailbox,relay,routeNotice,dockTest,runDock]=chapter("inbound",5)
  run(shop,mailbox)
  const routes=join(shop,"web/routes.go")
  const source=readFileSync(routes,"utf8")
  assert.ok(source.includes("return web.App{"))
  writeFileSync(routes,source.replace("import (",'import (\n"github.com/mbriggs/grail/mailbox"')
    .replace("return web.App{",relay+"\nreturn web.App{"))
  writeFileSync(join(shop,"domain/receiving.go"),routeNotice)
  checkTestEdit(shop,"web/receiving_test.go",[dockTest,runDock],
    code=>code.replace(/\s+Headers: \[\]mailer.Header\{category\},/,""),/missing delivery category/)
  const [notes,runNotes]=chapter("notes",2)
  const gallery=chapter("photo-gallery",2)
  const [countTest,runCount]=chapter("partial-updates",2)
  const [linkTest,runLinks]=chapter("packing-links",2)
  const [push,runPush]=chapter("push",2)
  const [feed,feedTest,runFeed]=chapter("supplier",3)
  const [report,runReport]=chapter("reporting",2)
  for (const app of shops) {
    writeFileSync(join(app,"domain/count_test.go"),countTest)
    run(app,runCount)
    writeFileSync(join(app,"domain/link_test.go"),linkTest)
    run(app,runLinks)
    writeFileSync(join(app,"domain/note_test.go"),notes)
    run(app,runNotes)
    checkTestEdit(app,"domain/gallery_test.go",gallery,
      code=>code.replace("delete(visible, id)",""),/expected both photos and captions to disappear/)
    writeFileSync(join(app,"domain/push_test.go"),push)
    run(app,runPush)
    writeFileSync(join(app,"domain/feed.go"),feed)
    writeFileSync(join(app,"domain/feed_test.go"),feedTest)
    run(app,runFeed)
    writeFileSync(join(app,"web/reporting_test.go"),report)
    run(app,runReport)
  }
  checkCapacity(single,assertions,rule,all)
  checkStocktake()
  await checkRecovery(page,serve,password)
  await checkStockChannel(page,serve,password)
}

function checkProducts() {
  const [initial,command,edit,update,form]=chapter("records",5)
  const path="domain/records_test.go"
  const save="updated, err := p.Save(ctx, db, edit)"
  const stale=/got "Enamel mug" with 5 in stock/
  for (const app of shops) {
    checkTestEdit(app,path,[initial,command],s=>s.replace("draft := p.New()","draft := domain.Product{}"),/cannot save untracked Product/)
    const source=initial.replace("if _, err := p.Destroy",edit+"\nif _, err := p.Destroy")
    const write=body=>source.replace(save,body)
    checkTestEdit(app,path,[source,command],()=>write(update),stale)
    const rename=write(update.replace(/.*p\.InventoryCount\.Set\(edit\.InventoryCount\).*/, ""))
    checkTestEdit(app,path,[rename,command],()=>write(form).replace('import (','import (\n"example.com/shop/domain/product"'),stale)
    writeFileSync(join(app,path),source)
    run(app,command,shopEnv(app))
  }
  checkQueries()
  checkStockChecks()
}

function checkQueries() {
  const [index,lookup,runLookup,low,lowTest,runLow,search,searchView,searchTest,runSearch]=chapter("queries",10)
  for (const app of shops) {
    const controller=readFileSync(join(app,"web/controllers/products/products_controller.go"),"utf8")
    assert.ok(controller.includes(index.trim()),"Index no longer matches the generated controller")
    checkTestEdit(app,"domain/lookup_test.go",[lookup,runLookup],
      s=>s.replace("jars.Sole(ctx, db); !errors.Is(err, record.","jars.Limit(1).Sole(ctx, db); !errors.Is(err, record."),
      /ambiguous label: <nil>/)
    writeFileSync(join(app,"domain/low.go"),low)
    const test=[lowTest,runLow]
    checkTestEdit(app,"domain/low_test.go",test,
      s=>s.replace("Products.ID.Asc()","Products.ID.Desc()"),/got Bowl, want Mug/)
    checkTestEdit(app,"domain/low_test.go",test,
      s=>s.replace("WalkLowStock(ctx, db, 2,","WalkLowStock(ctx, db, 3,"),/in batches \[3\]/)
    checkSearch(app,search,searchView,searchTest,runSearch)
  }
}

// Later chapters start from the plain index, so put it back.
function checkSearch(app,index,view,test,command) {
  const controller=join(app,"web/controllers/products/products_controller.go")
  const template=join(app,"web/views/products/index.html.grail")
  const [before,page]=[controller,template].map(file=>readFileSync(file,"utf8"))
  const edited=before.replace(/func \(c \*ProductsController\) Index[^]*?\n}\n/,()=>index)
    .replace("import (",'import (\n"net/url"\n"strconv"\n"strings"\n"github.com/mbriggs/grail/arel"\n"github.com/mbriggs/grail/record"')
  assert.ok(edited.includes("ContainsFold"),"Index was not replaced")
  try {
    writeFileSync(controller,edited)
    writeFileSync(template,view)
    checkTestEdit(app,"web/product_search_test.go",[test,command],
      s=>s.replace('q=plate&stock=low"','q=Plate_&stock=low"'),/Fatal|FAIL/)
    run(app,"go test -count=1 -v ./web -run '^TestProducts$'",shopEnv(app))
  } finally {
    writeFileSync(controller,before)
    writeFileSync(template,page)
    rmSync(join(app,"web/product_search_test.go"),{force:true})
  }
}

function checkProductController(app) {
  const routes=readFileSync(join(app,"web/resources.go"),"utf8")
  assert.ok(routes.includes("products.Actions("),"Check the product route registration")
  const controller=readFileSync(join(app,"web/controllers/products/products_controller.go"),"utf8")
  assert.ok(controller.includes("web.RecordForm[domain.Product, product.Input]"),"Check the product input type")
  assert.ok(controller.includes("c.LoadViews(index, show, productForms.New, productForms.Edit)"),"Check the product page bindings")
}

function checkStocktake() {
  const [setup,sql,generate,test,command,negative,rule,postgres,open,verify]=chapter("stocktake",10)
  const depot=join(workspace,"depot")
  run(root,setup.replaceAll(" ../depot",' "$DEPOT"'),{...process.env,DEPOT:depot})
  checkProductController(depot)
  const config=JSON.parse(readFileSync(join(depot,"grail.json"),"utf8"))
  assert.ok(config.records.some(r=>r.package==="domain" && r.output==="domain/records.gen.go"))
  writeFileSync(join(depot,"domain/queries.sql"),sql)
  run(depot,generate)
  const generated=readFileSync(join(depot,"domain/records.gen.go"),"utf8")
  assert.ok(generated.includes("type StockTotalsRow struct"))
  const path="domain/stock_test.go"
  const extend=source=>source.replace(/\n}\s*$/,"\n"+negative+"}\n")
  checkTestEdit(depot,path,[test,command],extend,/accepted a negative count/)
  writeFileSync(join(depot,path),extend(test))
  function addRule(app) {
    const input=join(app,"domain/product/input.go")
    const original=readFileSync(input,"utf8")
    writeFileSync(input,original.replace("return errs",rule+"return errs"))
  }
  const buildIDs=()=>execFileSync("go",["list","-export","-f","{{.BuildID}}","./domain","./domain/product"],
    {cwd:depot,encoding:"utf8"}).trim().split("\n")
  const [records,product]=buildIDs()
  addRule(depot)
  run(depot,command)
  const [same,changed]=buildIDs()
  assert.ok(records && same===records,"editing an input rebuilt the records")
  assert.notEqual(changed,product)

  if (!process.env.GRAIL_TEST_URL) return
  const pgdepot=join(workspace,"pgdepot")
  const env={...process.env,PGDEPOT:pgdepot,GRAIL_APP_TEST_URL:process.env.GUIDE_DEPOT_URL}
  assert.ok(env.GRAIL_APP_TEST_URL)
  const script=postgres.replaceAll(" ../pgdepot",' "$PGDEPOT"')
    .replace("postgres:///depot_test",'"$GUIDE_DEPOT_URL"')
  assert.ok(!script.includes("postgres:///"))
  run(root,script,env)
  checkProductController(pgdepot)
  addRule(pgdepot)
  const file=join(pgdepot,path)
  run(pgdepot,verify,env)
  const source=readFileSync(file,"utf8")
    .replace('"example.com/depot/internal/testapp"','"os"\n"github.com/mbriggs/grail/record/pg"\n"github.com/mbriggs/grail/testdb/pg"')
    .replace("db := testapp.Records(t)",open.trim())
  assert.ok(source.includes(open.trim()),"Use a rollback transaction for the second stocktake")
  writeFileSync(file,source)
  run(pgdepot,verify,env)
}

function checkGuestEdit(blog,guest,command) {
  const path="web/posts_test.go"
  const original=readFileSync(join(blog,path),"utf8")
  const after='webtest.AssertText(t, client.Get(path, 200), "42")'
  assert.ok(original.includes(after))
  const source=original.replace(after,after+"\n"+guest)
  checkTestEdit(blog,path,[source,command],code=>code.replace(/^change\.Set\(.*reader\.GetToken.*$/m,""),/POST \S+ returned 403, want 303: web: This form's token doesn't match/)
  run(blog,command)
}

function checkRateClients(app,clients,command) {
  const path="web/rates_test.go"
  const file=join(app,path)
  const original=readFileSync(file,"utf8")
  const source=original.replace(/path := post\(base, values, 303\).*\n\s*post\(base, values, 422\).*/,clients)
  assert.notEqual(source,original)
  try {
    checkTestEdit(app,path,[source,command],code=>code.replace("8bbc09d2e68f","8bbc09d2e68e"),
      /POST \S+ returned 303, want 422 \(redirects to/)
    run(app,command,shopEnv(app))
  } finally {
    writeFileSync(file,original)
  }
}

function checkScanner(app,scan,checks,command) {
  const path="web/parcels_test.go"
  const source=readFileSync(join(app,path),"utf8")
    .replace(/values := webtest.ExampleValues.*/,line=>line+"\n"+scan)
    .replace(/.*"Parcel saved\."\)\n(?=\teditPage := )/,line=>line+checks)
  assert.ok(source.includes(scan) && source.includes(checks))
  checkTestEdit(app,path,[source,command],
    code=>code.replace('.123456")','.123")'),/saved "parcel\[scanned_at\]" as/)
}

async function saveResource(page,button,status) {
  const sent=page.waitForResponse(r=>r.request().method()==="POST")
  await page.getByRole("button",{name:button,exact:true}).click()
  assert.equal((await sent).status(),status)
}

async function checkRates(page,origin) {
  const id="10AC3268-A6AB-4D35-BD42-8BBC09D2E68F"
  const amount="0.01234567890123456789"
  const reference=page.getByLabel("Reference")
  const price=page.getByLabel("Price")
  await page.goto(origin+"/rates/new")
  await reference.fill(id)
  await price.fill(amount+"00")
  await saveResource(page,"Save rate",303)
  await page.getByText(id.toLowerCase(),{exact:true}).waitFor()
  await page.getByText(amount,{exact:true}).waitFor()
  await page.getByRole("link",{name:"Edit rate"}).click()
  assert.equal(await reference.inputValue(),id.toLowerCase())
  assert.equal(await price.inputValue(),amount)

  await page.goto(origin+"/rates/new")
  await reference.fill(id.toLowerCase())
  await price.fill("1e3")
  await saveResource(page,"Save rate",422)
  await page.getByText("Enter a decimal number without an exponent.",{exact:true}).waitFor()
  assert.equal(await price.inputValue(),"1e3")
  await price.fill("0.02")
  await saveResource(page,"Save rate",422)
  await page.getByText("Reference is already in use.",{exact:true}).waitFor()
  assert.equal(await price.inputValue(),"0.02")
}

async function checkParcels(page,origin) {
  const fill = async (barcode,weight) => {
    await page.goto(origin+"/parcels/new")
    await page.getByLabel("Barcode").fill(barcode)
    await page.getByLabel("Depot").fill("West")
    await page.getByLabel("Manifest").fill("4294967296")
    await page.getByLabel("Weight").fill(weight)
    const when=page.getByLabel("Scanned at (UTC)")
    assert.equal(await when.getAttribute("type"),"datetime-local")
    await when.fill("2026-12-18T14:30")
  }
  const submit=status=>saveResource(page,"Save parcel",status)
  await fill("0071","0.25")
  await submit(303)
  await page.getByText("4294967296",{exact:true}).waitFor()
  await page.getByText("2026-12-18T14:30:00Z",{exact:true}).waitFor()
  await page.getByRole("link",{name:"Edit parcel"}).click()
  const scanned=page.getByLabel("Scanned at (UTC)")
  assert.equal(await scanned.inputValue(),"2026-12-18T14:30")
  await fill("0071","0.75")
  await submit(422)
  await page.getByText("Barcode is already in use.",{exact:true}).waitFor()
  assert.equal(await page.getByLabel("Weight").inputValue(),"0.75")
  assert.equal(await scanned.inputValue(),"2026-12-18T14:30")
  await page.getByLabel("Barcode").fill("0072")
  await submit(303)
  await page.getByText("0072",{exact:true}).waitFor()
  const saved=page.url()
  await page.getByRole("link",{name:"Edit parcel"}).click()
  await page.getByLabel("Barcode").fill("0071")
  await submit(422)
  await page.getByText("Barcode is already in use.",{exact:true}).waitFor()
  await page.goto(saved)
  await page.getByText("0072",{exact:true}).waitFor()
  await page.getByText("0.75",{exact:true}).waitFor()
  await checkStaleParcel(page,saved)

  // A scanner can submit an offset and more precision than a native control accepts.
  await page.getByRole("link",{name:"Edit parcel"}).click()
  await scanned.evaluate(field=>field.type="text")
  await scanned.fill("2024-02-29T23:40:30.123456-04:00")
  await submit(303)
  const instant=page.getByText("2024-03-01T03:40:30.123456Z",{exact:true})
  await instant.waitFor()
  await page.getByRole("link",{name:"Edit parcel"}).click()
  assert.equal(await scanned.evaluate(field=>field.type),"text")
  assert.equal(await scanned.inputValue(),"2024-03-01T03:40:30.123456")
  await submit(303)
  await instant.waitFor()
}

async function checkStaleParcel(page,saved) {
  await page.getByRole("link",{name:"Edit parcel"}).click()
  const editor=page.url()
  const other=await page.context().newPage()
  try {
    await other.goto(editor)
    const version=other.locator('input[name="version"]')
    assert.equal(await version.inputValue(),"0")
    await page.getByLabel("Weight").fill("0.5")
    await saveResource(page,"Save parcel",303)
    await page.getByText("0.5",{exact:true}).waitFor()

    const depot=other.getByLabel("Depot")
    const weight=other.getByLabel("Weight")
    await depot.fill("North")
    await saveResource(other,"Save parcel",409)
    assert.match(await other.getByRole("alert").innerText(),/Your changes were not saved/)
    assert.equal(await depot.inputValue(),"North")
    assert.equal(await weight.inputValue(),"0.75")
    assert.ok(await depot.isDisabled())
    assert.ok(await depot.evaluate(field=>field.form===null))
    assert.equal(await version.count(),0)
    assert.equal(await other.getByRole("button",{name:"Save parcel"}).count(),0)

    await other.getByRole("link",{name:"Review the latest version"}).click()
    assert.equal(other.url(),editor)
    assert.equal(await version.inputValue(),"1")
    assert.equal(await weight.inputValue(),"0.5")
    assert.equal(await depot.inputValue(),"West")
    await depot.fill("North")
    await saveResource(other,"Save parcel",303)
    await other.getByText("North",{exact:true}).waitFor()
  } finally {await other.close()}
  await page.goto(saved)
  await page.getByText("North",{exact:true}).waitFor()
  await page.getByText("0.5",{exact:true}).waitFor()
}

function checkShelf(move,assertions,command) {
  const test=join(shop,"web/products_test.go")
  const source=readFileSync(test,"utf8")
    .replace(/values := webtest.ExampleValues.*/,line=>line+'\nvalues.Set("product[shelf]", "A7")')
    .replace('webtest.AssertText(t, client.Get(path, 200), "42")',line=>line+"\n"+assertions)
  assert.ok(source.includes(assertions))
  writeFileSync(test,source)
  run(shop,command)
  const model=join(shop,"domain/product/input.go")
  const product=readFileSync(model,"utf8")
  writeFileSync(model,product.replace(move,""))
  const broken=spawnSync("sh",["-ec",command],{cwd:shop,encoding:"utf8"})
  assert.equal(broken.status,1,broken.stderr)
  assert.match(broken.stdout,/an incomplete form changed the shelf/)
  writeFileSync(model,product)
  run(shop,command)
}

function checkCapacity(single,assertions,rule,all) {
  for (const app of shops) {
    const env=shopEnv(app)
    run(app,single,env)
    const test=join(app,"web/products_test.go")
    const source=readFileSync(test,"utf8")
    const anchor='webtest.AssertText(t, client.Get(path, 200), "42")'
    assert.ok(source.includes(anchor))
    const extra=app===shop?assertions:assertions.replace(', "4294967296"',"")
    writeFileSync(test,source.replace(anchor,anchor+"\n"+extra))
    const before=spawnSync("sh",["-ec",single],{cwd:app,env,encoding:"utf8"})
    assert.equal(before.status,1,before.stderr)
    assert.match(before.stdout,/POST \S+ returned 303, want 422 \(redirects to/)
    const model=join(app,"domain/product/input.go")
    const product=readFileSync(model,"utf8")
    assert.ok(product.includes("return errs"))
    writeFileSync(model,product.replace("return errs",rule+"return errs"))
    run(app,single+all,env)
  }
}

try {
  execFileSync("go",["build","-o",join(workspace,"guides"),".."],{stdio:"inherit"})
  await withServer("exec ./guides",async address=>{
    origin=address
    examples=await readSite(browser,origin)
    const context=await browser.newContext({
      colorScheme:"light",timezoneId:"America/Toronto"
    })
    await privateClipboard(context)
    const page=await context.newPage()
    page.setDefaultTimeout(6000)
    process.env.SHOP=shop
    await tutorial(page)
    assert.deepEqual([...examples.keys()],[],"untested guide examples")
  },workspace,{...process.env,GRAIL_RELOAD_VIEWS:"0",GRAIL_ENV:"test"})
} finally {await browser.close()}

function withShop(serve,visit,cwd=shop,env=process.env,setup="") {
  return withServer(setup+"exec "+serve,(address,nextBuild)=>
    visit(address+"/products",async()=>await nextBuild()+"/products"),cwd,env)
}

async function withServer(script,visit,cwd,env,{detached=false,firstError}={}) {
  const server=spawn("sh",["-ec",script],{cwd,env,detached,stdio:["ignore","inherit","pipe"]})
  try {
    const lines=createInterface({input:server.stderr})
    // The test binds port zero. Reloading servers keep this address and may
    // report it before the first build finishes.
    async function listening() {
      const options={signal:AbortSignal.timeout(60000),close:["close"]}
      let pkg="", origin
      for await (const [line] of on(lines,"line",options)) {
        if (firstError?.test(line)) {
          firstError=null
        } else {
          // Go prints the package and the actual compiler diagnostic on separate lines.
          if (pkg) assert.fail(pkg+"\n"+line)
          if (line.startsWith("# ")) {
            pkg=line
            continue
          }
          const address=line.match(/127\.0\.0\.1:\d+/)
          assert.ok(address,line)
          origin="http://"+address[0]
        }
        if (origin && !firstError) return origin
      }
      assert.fail(pkg || "Server closed before reporting a listening address")
    }
    const address=await listening()
    // The server holds this request until the latest edit is built.
    async function nextBuild() {
      const response=await fetch(address,{redirect:"manual",signal:AbortSignal.timeout(60000)})
      const body=await response.text()
      assert.ok(response.status<500,response.status+"\n"+body)
      return address
    }
    if (script.trim().endsWith("grail server")) await nextBuild()
    await visit(address,nextBuild,lines)
  } finally {
    if (server.exitCode===null) {
      const done=once(server,"close")
      // Stop go run and its child together, as Ctrl+C would in a terminal.
      if (detached) process.kill(-server.pid,"SIGINT")
      else server.kill("SIGINT")
      await done
    }
  }
}

async function checkFrames(page,serve) {
  const [name,partial,binding,wrapper,request,install,panel]=chapter("templates",7)
  const controller=join(shop,"web/controllers/products/products_controller.go")
  const before=readFileSync(controller,"utf8")
  assert.ok(before.includes("c.LoadViews(index, show, productForms.New, productForms.Edit)"),"Check the shop page bindings")
  const after=before.replace(/show := web.Page\("products\/show".*/,binding.trim())
  assert.notEqual(before,after)
  writeFileSync(controller,after)
  const view=join(shop,"web/views/products/show.html.grail")
  const body=readFileSync(view,"utf8")
  const good=wrapper.replace("<!-- Existing product markup -->",()=>body)
  const typo=good.replace("data.Name","data.Nmae")
  assert.notEqual(typo,good)
  writeFileSync(view,typo)
  await withServer("exec "+serve,async (address,nextBuild)=>{
    const unavailable=await page.goto(address+"/products")
    assert.equal(unavailable.status(),503)
    assert.equal(unavailable.headers()["cache-control"],"no-store")
    assert.match(await page.locator("body").innerText(),/unknown field Nmae on domain\.Product/)
    assert.equal((await page.request.get(address+"/parcels")).status(),200)
    writeFileSync(view,good)
    assert.equal((await page.reload()).status(),200)
    await page.getByText("Enamel mug").click()
    await page.locator("main h1").waitFor()
    writeFileSync(view,typo)
    assert.equal((await page.reload()).status(),503)
    assert.match(await page.locator("body").innerText(),/unknown field Nmae on domain\.Product/)
    const repaired=good.replace("<dt>Name</dt>","<dt>Product name</dt>")
    writeFileSync(view,repaired)
    await page.reload()
    await page.getByText("Product name",{exact:true}).waitFor()
    writeFileSync(view,good)
    await page.reload()
    await page.getByText("Name",{exact:true}).waitFor()
    for (const target of ["product_panel","another_panel"]) {
      const message=page.waitForEvent("console",m=>m.type()==="log" && m.text().includes("turbo-frame"))
      const script=request.replace("product_panel",target)
      await page.evaluate("(async()=>{"+script+"})()")
      const [vary,html]=await Promise.all((await message).args().map(a=>a.jsonValue()))
      assert.match(vary,/\bTurbo-Frame\b/i)
      assert.match(html,/<turbo-frame id="product_panel" data-turbo="false">/)
      assert.ok(html.includes("Enamel mug"))
      assert.equal(html.includes("<main>"),target==="another_panel")
    }
    run(shop,install)
    const index=join(shop,"web/views/products/index.html.grail")
    const list=readFileSync(index,"utf8")
    writeFileSync(index,list+"\n"+panel)
    const loaded=page.locator("turbo-frame#product_panel")
    await nextBuild()
    await page.goto(address+"/products")
    await loaded.getByText("Enamel mug").waitFor()
    assert.equal(await loaded.locator("h1").count(),0,"Turbo should leave the layout out of the panel")
    // The panel's link has to leave the frame.
    await Promise.all([page.waitForURL(/\/products\/1\/edit$/),loaded.getByRole("link",{name:/edit/i}).click()])
    await page.getByLabel(/Inventory count/i).waitFor()
    writeFileSync(index,list)
  },shop,process.env,{firstError:/view reload: template rejected.*products\/show\.html\.grail.*Nmae/})
  return [name,partial]
}

function checkNestedRoutes() {
  const [lookup,controller,registration,test,verify]=chapter("nested-routes",5)
  writeFileSync(join(shop,"domain/review.go"),lookup)
  writeFileSync(join(shop,"web/controllers/reviews_controller.go"),controller)
  const path=join(shop,"web/resources.go")
  const before=readFileSync(path,"utf8")
  const after=before.replace(/web\.NewRoutes\(mux\)\.Resources\(pathProducts,.*/,registration.trim())
  assert.notEqual(before,after)
  writeFileSync(path,after)
  writeFileSync(join(shop,"web/reviews_test.go"),test)
  run(shop,verify)
}

function checkReviews() {
  const [generate,ownership,apply,status,rollback,pending,forward,code,check,third,filter]=chapter("reviews",11)
  const [sql,generateReport,report,runReport,bowl,tie,band,candidates,shortlist]=chapter("review-report",9)
  for (const app of shops) {
    const env=shopEnv(app)
    run(app,generate,env)
    const dir=join(app,"db/migrate")
    const migration=join(dir,readdirSync(dir).find(name=>name.endsWith("_create_reviews.sql")))
    const ddl=readFileSync(migration,"utf8")
    const clause='REFERENCES "products" (id)'
    assert.ok(ddl.includes(clause+","))
    writeFileSync(migration,ddl.replace(clause,ownership.trim()))
    const config=join(app,"grail.json")
    const settings=JSON.parse(readFileSync(config,"utf8"))
    assert.equal(settings.records.find(r=>r.package==="domain").associations,true)
    writeFileSync(config,JSON.stringify(settings))
    run(app,apply,env)
    const before=execFileSync("sh",["-ec",status],{cwd:app,env,encoding:"utf8"}).trim()
    assert.match(before,/up +\d+ .*_create_reviews\.sql$/)
    assert.doesNotMatch(before,/^down /m)
    const records=join(app,"domain/records.gen.go")
    const expected=readFileSync(records,"utf8")
    assert.match(expected,/type Review struct/)
    const after=execFileSync("sh",["-ec",rollback],{cwd:app,env,encoding:"utf8"})
    assert.match(after,/^down +\d+ .*_create_reviews\.sql$/m)
    assert.doesNotMatch(readFileSync(records,"utf8"),/type Review struct/)
    const failure=spawnSync("sh",["-ec",pending],{cwd:app,env,encoding:"utf8"})
    assert.equal(failure.status,1)
    assert.match(failure.stderr,/pending migrations: .*_create_reviews\.sql/)
    run(app,forward,env)
    assert.equal(readFileSync(records,"utf8"),expected)
    const test=join(app,"domain/reviews_test.go")
    writeFileSync(test,code)
    run(app,check,env)
    const more=code.replace(/.*r.Body.Set\("Keeps tea warm"\).*/,line=>line+"\n\t\t"+third.trim())
    assert.notEqual(more,code)
    writeFileSync(test,more)
    const unfiltered=spawnSync("sh",["-ec",runReport],{cwd:app,env,encoding:"utf8"})
    assert.equal(unfiltered.status,1)
    assert.match(unfiltered.stdout,/unexpected product list/)
    const scoped=more.replace(/latest := .*/,filter.trim())
    assert.notEqual(scoped,more)
    writeFileSync(test,scoped)
    run(app,check,env)
    writeFileSync(join(app,"domain/queries.sql"),sql)
    run(app,generateReport,env)
    const rank=scoped.trimEnd().slice(0,-1)+report+"\n}"
    writeFileSync(test,rank)
    run(app,runReport,env)
    const call="table, err := RankProducts(ctx, db)"
    const tied=rank.replace(call,bowl+"\n"+call).replace(/if len\(table\)[^]*?\n}/,tie)
    assert.ok(tied.includes(tie) && tied.includes(bowl))
    writeFileSync(test,tied)
    run(app,runReport,env)
    const queryFile=join(app,"domain/queries.sql")
    writeFileSync(join(app,"domain/review_range.go"),band)
    const named=app===shop?candidates:candidates.replace(/:(min_reviews|max_reviews|take)\b/g,"@$1")
    const selectNames=tied.trimEnd().slice(0,-1)+shortlist+"\n}"
    writeFileSync(test,selectNames)
    writeFileSync(queryFile,sql+"\n"+named)
    run(app,generateReport,env)
    run(app,runReport,env)

    // A left join still gives each unreviewed product one row.
    const zero=selectNames.replace("MaxReviews: 2","MaxReviews: 0")
    assert.notEqual(zero,selectNames)
    writeFileSync(test,zero)
    writeFileSync(queryFile,sql+"\n"+named.replaceAll("count(r.id)","count(*)"))
    run(app,generateReport,env)
    const wrong=spawnSync("sh",["-ec",runReport],{cwd:app,env,encoding:"utf8"})
    assert.equal(wrong.status,1)
    assert.match(wrong.stdout,/got \[\] with error <nil>, want \[Cup Plate\]/)
    writeFileSync(queryFile,sql+"\n"+named)
    run(app,generateReport,env)
    run(app,runReport,env)
  }
}

function writeMigration(app,generate,suffix,sql) {
  run(app,generate,shopEnv(app))
  const dir=join(app,"db/migrate")
  const files=readdirSync(dir).filter(name=>name.endsWith(suffix))
  assert.equal(files.length,1,suffix)
  writeFileSync(join(dir,files[0]),sql)
}

function checkStockChecks() {
  const [generate,sql,apply,source,command]=chapter("composite-keys",5)
  for (const app of shops) {
    writeMigration(app,generate,"_create_stock_checks.sql",sql)
    run(app,apply,shopEnv(app))
    const records=readFileSync(join(app,"domain/records.gen.go"),"utf8")
    assert.ok(records.includes("func (opsStockCheck) Find("))
    checkTestEdit(app,"domain/stock_checks_test.go",[source,command],
      s=>s.replace('checks.Update(ctx, db, "north"','checks.Update(ctx, db, "south"'),
      /expected south 5 and north 3, got south 3 and north 4/)
  }
}

function checkStockView() {
  const [generate,sql,config,apply,source,check,testPG]=chapter("stock-view",7)
  for (const app of shops) {
    const env=shopEnv(app)
    writeMigration(app,generate,"_publish_available_items.sql",sql)
    writeFileSync(join(app,"grail.json"),config)
    const steps=apply.trim().split("\n")
    assert.equal(steps.length,3)
    const [migrate,inspect,generateCheck]=steps
    run(app,migrate,env)
    const catalog=JSON.parse(execFileSync("sh",["-ec",inspect],{cwd:app,env,encoding:"utf8"}))
    const view=catalog.find(table=>table.Name==="available_items")
    assert.equal(view?.Kind,"view")
    assert.deepEqual(view.Columns.map(c=>c.Name),["id","name"])
    run(app,generateCheck,env)
    writeFileSync(join(app,"packing/stock_test.go"),source)
    run(app,app===shop ? check : testPG,env)
  }
}

async function checkValidation(page,serve,validate,layout,model,translate) {
  const file=join(shop,"domain/product/input.go")
  const source=readFileSync(file,"utf8")
  const updated=source.replace(/func \(in Input\) Validate[^]*?\n}/,validate)
  assert.notEqual(updated,source)
  const relabelled=updated.replace('label:"Inventory count"','label:"Units on hand"')
  assert.notEqual(relabelled,updated)
  const controller=join(shop,"web/controllers/products/products_controller.go")
  const original=readFileSync(controller,"utf8")
  const localized=original.replace("import (","import (\n"+model)
    .replace("if !f.OK() {",line=>line+"\n"+translate)
  assert.ok(localized.includes(translate))
  const newView=join(shop,"web/views/products/new.html.grail")
  const stock=readFileSync(newView,"utf8")
  const custom=stock.replace("{{ f.Rows() }}",layout)
  assert.notEqual(custom,stock)
  writeFileSync(newView,custom)
  writeFileSync(file,updated)
  await withShop(serve,async (products,nextBuild)=>{
    await page.goto(products+"/new")
    await page.getByLabel("Inventory count").waitFor()
    assert.deepEqual(await page.locator("form label").allTextContents(),["Inventory count","Name"])
    await page.getByLabel("Name").fill("Coffee")
    await page.getByLabel("Inventory count").fill("-1")
    await page.getByText("Save product").click()
    await page.getByText("Enter zero or more.").waitFor()
    assert.equal(await page.getByLabel("Name").inputValue(),"Coffee")
    writeFileSync(newView,stock)
    writeFileSync(file,relabelled)
    products=await nextBuild()
    for (const path of ["/new","/1/edit"]) {
      await page.goto(products+path)
      const count=page.getByLabel("Units on hand")
      assert.equal(await count.getAttribute("name"),"product[inventory_count]")
    }
    writeFileSync(file,updated)
    products=await nextBuild()
    await page.goto(products)
    await page.getByText("Enamel mug").click()
    await page.getByText("Edit product").click()
    await page.getByLabel("Name").fill("New name")
    await page.getByLabel(/Inventory count/i).fill("-1")
    const response=page.waitForResponse(r=>r.request().method()==="POST")
    await page.getByText("Save product").click()
    assert.equal((await response).status(),422)
    await page.getByText("Enter zero or more.").waitFor()
    assert.equal(await page.getByLabel("Name").inputValue(),"New name")
    assert.equal(await page.getByLabel(/Inventory count/i).inputValue(),"-1")
    await page.getByLabel("Name").fill("")
    await page.getByLabel(/Inventory count/i).fill("five")
    await page.getByText("Save product").click()
    await page.getByText("Name is required.").waitFor()
    await page.getByText("Enter a whole number.").waitFor()
    assert.equal(await page.getByLabel(/Inventory count/i).inputValue(),"five")
    assert.equal(await page.getByRole("alert").count(),2)
    await page.goto(products)
    await page.getByText("Enamel mug").click()
    await page.getByText("5",{exact:true}).waitFor()
    writeFileSync(controller,localized)
    products=await nextBuild()
    await page.goto(products)
    await page.getByText("Enamel mug").click()
    await page.getByText("Edit product").click()
    await page.getByLabel(/Inventory count/i).fill("-1")
    await page.getByText("Save product").click()
    await page.getByText("Saisissez zéro ou plus.").waitFor()
    await page.getByLabel("Name").fill("")
    await page.getByText("Save product").click()
    await page.getByText("Name is required.").waitFor()
    await page.getByText("Saisissez zéro ou plus.").waitFor()
  })
}

// Add a version, then a choice with no column, to a shop of its own. Later
// chapters edit the first shop's product files without either change.
function checkChoice(generate,[up,down,compare,edit,remove],[fields,save,notify]) {
  const app=join(workspace,"versioned")
  run(root,'go run ./cmd/grail new --sqlite --module example.com/shop --source "$PWD" "$GUIDE_WORKSPACE/versioned"')
  run(app,generate+"bin/grail generate install job\nbin/grail generate migration AddLockVersionToProducts")
  const change=(path,...edits)=>{
    const file=join(app,path)
    let source=readFileSync(file,"utf8")
    for (const [before,after] of edits) {
      assert.ok(source.includes(before),path+": "+before)
      source=source.replaceAll(before,()=>after)
    }
    writeFileSync(file,source)
  }
  const migration=readdirSync(join(app,"db/migrate")).find(name=>name.endsWith("_add_lock_version_to_products.sql"))
  const file=join(app,"db/migrate",migration)
  const divider=readFileSync(file,"utf8").split("\n").find(line=>line.startsWith("----"))
  assert.ok(divider,"migration divider")
  writeFileSync(file,up+"\n"+divider+"\n\n"+down)
  run(app,"bin/grail db:migrate")

  change("domain/product/input.go",
    ["type Input struct {","type Input struct {\nNotify bool"],
    ["db record.DB, id int64)","db record.DB, id int64, version int64)"],
    ["next := in.apply(*row)",compare+"next := in.apply(*row)"])
  writeFileSync(join(app,"domain/product/notify.go"),notify)
  change("web/controllers/products/products_controller.go",
    ['import (','import (\n"net/http"\n"github.com/mbriggs/grail/record"'],
    ["var productFields = ",fields+"\nvar productColumns = "],
    ["(*ProductsController).find, productFields)","(*ProductsController).find, productFields).WithConflict(record.ErrStale)"],
    ["Update:  web.WithID","Update: web.WithVersion"],["Destroy: web.WithID","Destroy: web.WithVersion"],
    ["c.save(ctx, 0)","c.save(ctx, 0, 0)"],
    ["save(ctx context.Context, id int64)","save(ctx context.Context, id int64, version int64)"],
    ["Destroy(ctx context.Context, id int64)","Destroy(ctx context.Context, id int64, version int64)"],
    ["Products.Destroy(ctx, c.DB, id)","Products.Destroy(ctx, c.DB, id, version)"],
    ["domain.Product{}, c.Request","domain.Product{LockVersion: version}, c.Request"],
    ["row, err := in.Save(ctx, c.DB, id)\n",save])
  writeFileSync(join(app,"web/views/products/edit.html.grail"),"<h2>Edit product</h2>\n"+edit)
  change("web/views/products/show.html.grail",['{{ ButtonTo("Delete product", view.Paths.Show(data.ID), method: "delete") }}\n',remove])
  change("web/products_test.go",
    ['url.Values{"_method": {"PUT"}}','url.Values{"_method": {"PUT"}, "version": {"0"}}'],
    ['values.Set("_method", "PATCH")','values.Set("_method", "PATCH")\nvalues.Set("version", "0")'],
    ['url.Values{"_method": {"DELETE"}}','url.Values{"_method": {"DELETE"}, "version": {"1"}}'],
    ['	post(path, values, 303)\n',`values["product[notify]"] = []string{"0", "1"}
values.Set("product[inventory_count]", "twelve")
webtest.AssertChecked(t, post(path, values, 422), "product[notify]", true)
values.Set("product[inventory_count]", "12")
post(path, values, 303)
values.Set("product[name]", "late")
stale := post(path, values, 409)
webtest.AssertControlValue(t, stale, "product[name]", "late")
webtest.AssertChecked(t, stale, "product[notify]", true)
stats, err := product.Notices.Stats(t.Context(), db)
if err != nil || stats.Ready != 1 { t.Fatal("expected one notice", stats, err) }
`],
    ['import (','import (\n"example.com/shop/domain/product"'])
  run(app,"bin/grail db:prepare\ngo test -count=1 -v ./web -run '^TestProducts$'")
}

async function checkSessions(page,serve) {
  const [install,preparePG,tests,createUser,filters]=chapter("authentication",5)
  const password=sellerPassword
  async function signIn() {
    await page.getByLabel("Email address").fill("seller@example.org")
    await page.getByLabel("Password").fill(password)
    await page.getByRole("button",{name:"Sign in"}).click()
  }
  function prepare(cwd,env) {
    execFileSync("sh",["-ec",install+(env.GRAIL_APP_TEST_URL ? preparePG : "")+tests],{cwd,env,stdio:"inherit"})
    run(cwd,"go mod tidy -diff",env)
    execFileSync("sh",["-ec",createUser],{cwd,env,input:password+"\n"})
  }
  prepare(shop,process.env)
  if (process.env.GRAIL_TEST_URL) {
    const env=shopEnv(pgshop)
    prepare(pgshop,env)
    await withShop(serve,async products=>{
      await page.goto(products)
      await signIn()
      await page.getByText("New product").waitFor()
    },pgshop,env)
  }
  await withShop(serve,async (products,nextBuild)=>{
    await page.goto(products)
    await page.getByLabel("Email address").waitFor()
    assert.equal(new URL(page.url()).pathname,"/session/new")
    const file=join(shop,"web/controllers/products/products_controller.go")
    writeFileSync(file,readFileSync(file,"utf8")+"\n"+filters)
    products=await nextBuild()
    await page.goto(products)
    await page.getByText("Enamel mug").click()
    await page.getByText("Edit product").click()
    await page.getByLabel("Email address").waitFor()
    assert.equal(new URL(page.url()).pathname,"/session/new")
    await signIn()
    await page.getByLabel(/Inventory count/i).fill("8")
    await page.getByText("Save product").click()
    await page.getByText("8",{exact:true}).waitFor()
    await page.goto(new URL("/session",products).href)
    await page.getByText("Signed in as seller@example.org").waitFor()
    await page.getByRole("button",{name:"Sign out"}).click()
    await page.getByLabel("Email address").waitFor()
    await page.goto(products)
    await page.getByText("Enamel mug").click()
    await page.getByText("Edit product").click()
    await page.getByLabel("Email address").waitFor()
  })
}

function checkReviewWorker([review,register,check]) {
  writeFileSync(join(shop,"domain/restock_review.go"),review)
  const path=join(shop,"cmd/worker/queues.go")
  const original=readFileSync(path,"utf8")
  const marker="\t// grail:jobs\n"
  assert.ok(original.includes(marker))
  let source=original.replace(marker,()=>register+marker)
  if (!source.includes('"example.com/shop/domain"')) source=source.replace("import (",'import (\n"example.com/shop/domain"')
  writeFileSync(path,source)
  try {
    assert.match(run(shop,check),/Worker configuration is valid/)
  } finally {
    writeFileSync(path,original)
  }
}

async function checkDeployment(page) {
  const [build,sqlite,worker,conflict,server,production]=chapter("deployment",6)
  for (const app of shops) {
    const env=shopEnv(app)
    const target=app===shop?"shop-build":"pgshop-build"
    run(app,build.replaceAll("../shop-build","../"+target),env)
    assert.match(run(app,production,env),/Deployment settings passed\./)
    const hostless=spawnSync("sh",["-ec",production.replace("GRAIL_ALLOWED_HOSTS=shop.example.org","")],{cwd:app,env,encoding:"utf8"})
    assert.equal(hostless.status,1)
    assert.match(hostless.stderr,/GRAIL_ALLOWED_HOSTS/)
    for (const name of ["server","worker","migrate"]) {
      const binary=join(workspace,target,name)
      const info=JSON.parse(execFileSync("go",["version","-m","-json",binary],{encoding:"utf8"}))
      const has=path=>info.Deps.some(dep=>dep.Path===path)
      assert.equal(has("github.com/jackc/pgx/v5"),app===pgshop,binary+" PostgreSQL driver")
      assert.equal(has("modernc.org/sqlite"),app===shop,binary+" SQLite driver")
    }
    const settings=(app===shop?sqlite:"")+worker.replace("../shop-build","../"+target)
    const bad=spawnSync("sh",["-ec",settings+conflict],{cwd:app,env,encoding:"utf8"})
    assert.equal(bad.status,1,bad.stderr)
    assert.match(bad.stdout,/Worker configuration is valid/)
    assert.match(bad.stderr,/choose either MAIL_OUTBOX or SMTP_ADDRESS/)
    const start=server.replace("127.0.0.1:3000","127.0.0.1:0").replace("./server","exec ./server")
    await withServer(settings+start,async origin=>{
      assert.equal((await page.request.get(origin+"/up")).status(),200)
      await page.goto(origin+"/session/new")
      await page.getByLabel("Email address").fill("seller@example.org")
      await page.getByLabel("Password").fill(sellerPassword)
      await page.getByRole("button",{name:"Sign in"}).click()
      await page.goto(origin+"/products")
      await page.getByText("Enamel mug").waitFor()
      await page.goto(origin+"/session")
      await page.getByRole("button",{name:"Sign out"}).click()
      await page.getByLabel("Email address").waitFor()
    },app,env)
    const proxy=start.replace("unset GRAIL_TRUSTED_PROXIES","export GRAIL_TRUSTED_PROXIES=127.0.0.1/32")
    await withServer(settings+proxy,async origin=>{
      assert.equal((await page.request.get(origin+"/up")).status(),200)
      assert.equal((await page.request.get(origin+"/session/new")).status(),400)
      const headers={"X-Forwarded-Proto":"https","X-Forwarded-For":"192.0.2.12"}
      assert.equal((await page.request.get(origin+"/session/new",{headers})).status(),200)
    },app,env)
  }
}

async function checkMailPreview(page,preview) {
  const env={...process.env,RESET_KEY:"",DATABASE_URL:"invalid",GRAIL_SQLITE_PATH:"/missing/shop.sqlite3"}
  for (const app of shops) {
    await withServer("exec "+preview,async (address,_,log)=>{
      const open=async name=>{
        await page.goto(address)
        await page.getByText("Password reset").waitFor()
        await page.getByRole("link",{name:name+" for Password reset",exact:true}).click()
        return page.locator("body").innerText()
      }
      const sample="https://shop.example.org/passwords/preview/edit"
      const headers=await open("Headers")
      assert.match(headers,/^From: "?Shop"? <shop@example\.org>$/m)
      assert.match(headers,/^To: reader@example\.org$/m)
      assert.match(headers,/^Subject: Reset your password$/m)
      assert.match(headers,/^Message-ID: <preview@example\.org>$/m)
      assert.ok(!headers.includes(sample))
      const html=await open("HTML")
      assert.match(html,/15 minutes/)
      assert.equal(await page.locator("a").getAttribute("href"),sample)
      const plain=await open("Plain text")
      assert.ok(plain.split(/\r?\n/).includes(sample))
      assert.match(plain,/15 minutes/)
      const body=page.locator("body")
      const file=kind=>join(app,"domain/password_mailer/reset."+kind+".grail")
      const original=kind=>readFileSync(file(kind),"utf8")
      const text=original("text"), markup=original("html")
      const change=src=>src.replace("ignore this message","you can ignore this email")
      try {
        writeFileSync(file("text"),change(text))
        await page.reload()
        assert.equal(await body.innerText(),change(plain))
        assert.notEqual(change(plain),plain)
        assert.equal(await open("HTML"),html)
        writeFileSync(file("html"),change(markup))
        await page.reload()
        assert.equal(await body.innerText(),change(html))
        assert.notEqual(change(html),html)
        writeFileSync(file("html"),markup.replace("data.Lifetime","data.Lifetme"))
        const diagnostic=once(log,"line",{signal:AbortSignal.timeout(10000)})
        assert.equal((await page.reload()).status(),500)
        assert.match(await body.innerText(),/Preview unavailable.*server log/)
        assert.doesNotMatch(await body.innerText(),/Lifetme/)
        assert.match((await diagnostic)[0],/reset\.html\.grail.*Lifetme/)
      } finally {
        writeFileSync(file("text"),text)
        writeFileSync(file("html"),markup)
      }
      assert.equal((await page.reload()).status(),200)
      assert.equal(await body.innerText(),html)
    },app,env,{detached:true})
  }
}

async function checkPasswordMail(page) {
  const [preview,settings,server]=chapter("password-reset",3)
  await checkMailPreview(page,preview)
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
    assert.equal(await page.getByLabel("New password").getAttribute("minlength"),"12")
    await page.getByLabel("New password").fill(updated)
    await page.getByLabel("Confirm password").fill(updated)
    const submitted=page.waitForRequest(req=>req.method()==="POST")
    await page.getByRole("button",{name:"Update password"}).click()
    const request=await submitted
    assert.ok(request.url()===new URL("/passwords",products).href,"unexpected reset address")
    const payload=new URLSearchParams(request.postData())
    assert.equal(payload.get("_method"),"PATCH")
    assert.ok(payload.get("token")===new URL(local).pathname.split("/")[2],"missing reset token")
    await page.getByLabel("Email address").fill("seller@example.org")
    await page.getByLabel("Password").fill(updated)
    await page.getByRole("button",{name:"Sign in"}).click()
    await page.getByText("Signed in as seller@example.org").waitFor()
    await page.goto(local)
    await page.getByText(/Request a new link/).waitFor()
  },shop,{...process.env,LOCAL_MAIL:outbox},config)
  return updated
}

async function checkPortrait(page,serve,app,password,blocks) {
  const [migrate,store,controller,route,limits,form,check]=blocks
  const env=shopEnv(app)
  run(app,migrate,env)
  mkdirSync(join(app,"photos"))
  writeFileSync(join(app,"photos/store.go"),store)
  mkdirSync(join(app,"web/controllers/users"))
  writeFileSync(join(app,"web/controllers/users/portrait_controller.go"),controller)
  const routes=join(app,"web/resources.go")
  writeFileSync(routes,readFileSync(routes,"utf8")
    .replace("import (",'import (\n"example.com/shop/photos"\n"example.com/shop/web/controllers/users"')
    .replace("// grail:resources",route+"\n// grail:resources")
    .replace("web.FormProtection{SessionCookie: controllers.SessionCookie}",limits.trim()))
  const show=join(app,"web/views/session/show.html.grail")
  writeFileSync(show,readFileSync(show,"utf8")+"\n"+form)
  assert.ok(check.endsWith(serve))
  const config=check.indexOf("export PORTRAIT_DIR=")
  assert.ok(config>0)
  run(app,check.slice(0,config),env)
  const setup=check.slice(config,-serve.length)
  await page.context().clearCookies()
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
    const portrait=join(workspace,"downloaded-portrait.png")
    await (await download).saveAs(portrait)
    assert.deepEqual(readFileSync(portrait),buffer)
    const url=new URL("/portrait",products).href
    const range=await page.request.get(url,{headers:{Range:"bytes=0-7"}})
    assert.equal(range.status(),206)
    assert.equal(range.headers()["content-range"],"bytes 0-7/"+buffer.length)
    assert.equal(range.headers()["x-content-type-options"],"nosniff")
    assert.equal(range.headers()["content-disposition"],"attachment; filename=portrait")
    assert.deepEqual(await range.body(),buffer.subarray(0,8))
    const multi=await page.request.get(url,{headers:{Range:"bytes=0-1,4-6"}})
    assert.equal(multi.status(),416)
    assert.equal(multi.headers()["content-range"],"bytes */"+buffer.length)
    await upload.setInputFiles({name:"bad.png",mimeType:"image/png",buffer:Buffer.from("invalid")})
    const rejected=page.waitForResponse(r=>r.url()===url && r.request().method()==="POST")
    await page.getByRole("button",{name:"Upload"}).click()
    assert.equal((await rejected).status(),422)
    await page.getByText("Choose a readable image. Your portrait is unchanged.").waitFor()
    assert.deepEqual(await (await page.request.get(url)).body(),buffer)
    assert.equal(readdirSync(join(app,"private")).length,1,"Rejected upload reserved a portrait key")
    const preview=await page.goto(new URL("/portrait?small",products).href)
    assert.equal(preview.headers()["content-type"],"image/png")
    assert.ok(await page.locator("img").evaluate(img=>img.naturalWidth>0 && img.naturalWidth<=256))
    const dir=join(app,"private")
    const key=readdirSync(dir).find(k=>readdirSync(join(dir,k)).includes("small.png"))
    assert.ok(key)
    rmSync(join(dir,key,"small.png"))
    assert.equal((await page.request.get(url+"?small")).status(),404)
    assert.deepEqual(await (await page.request.get(url)).body(),buffer)
  },app,env,setup)
}

async function firstDelivery(page,products,app,edit) {
  await page.goto(products)
  await page.getByText("New product").click()
  await page.getByLabel("Name").fill("Enamel mug")
  await page.getByLabel(/Inventory count/i).fill("3")
  await page.getByText("Save product").click()
  await page.getByText("Enamel mug").waitFor()
  const path=join(app,"web/views/products/show.html.grail")
  writeFileSync(path,readFileSync(path,"utf8").replace("</dl>","</dl>\n"+edit))
  await page.reload()
  await page.getByText(/Low stock/).waitFor()
}

async function raiseStock(page) {
  await page.getByText("Edit product").click()
  await page.getByLabel(/Inventory count/i).fill("5")
  await page.getByText("Save product").click()
  await page.getByText("5",{exact:true}).waitFor()
  assert.equal(await page.getByText(/Low stock/).count(),0)
}

async function checkLayout(page,products) {
  const path=join(shop,"web/views/products/edit.html.grail")
  const edit=readFileSync(path,"utf8")
  try {
    writeFileSync(path,edit.replace("Save product","Save changes"))
    await page.getByText("Edit product").click()
    await page.getByRole("button",{name:"Save changes"}).waitFor()
    await page.goto(products+"/new")
    await page.getByRole("button",{name:"Save product"}).waitFor()
  } finally {
    writeFileSync(path,edit)
  }
}

async function checkRoutes(page,serve) {
  const [registration,show]=chapter("routing",2)
  const path=join(shop,"web/resources.go")
  const routes=readFileSync(path,"utf8")
  assert.ok(routes.replaceAll("\n\t","\n").includes(registration.trim()))
  const controller=readFileSync(join(shop,"web/controllers/products/products_controller.go"),"utf8")
  assert.ok(controller.includes(show.trim()),"Check the Show binding in the routing guide")
  try {
    await withServer("exec "+serve,async (address,nextBuild)=>{
      assert.equal((await page.goto(address+"/products")).status(),200)
      const mug=await page.getByRole("link",{name:"Enamel mug",exact:true}).getAttribute("href")
      assert.match(mug,/^\/products\/\d+$/)
      const id=mug.split("/").at(-1)
      assert.equal((await page.goto(address+mug+"?id=zero")).status(),200)
      await page.getByText("Enamel mug",{exact:true}).first().waitFor()
      for (const path of ["/products/zero?id="+id,"/products/98765"]) {
        assert.equal((await page.goto(address+path)).status(),404,path)
      }
      writeFileSync(path,routes.replace('const pathProducts = "products"','const pathProducts = "catalog"'))
      address=await nextBuild()
      for (const url of ["/products","/catalog/zero/edit","/catalog/98765/edit"]) {
        assert.equal((await page.goto(address+url)).status(),404,url)
      }
      await page.goto(address+"/catalog")
      await page.getByText("Enamel mug").click()
      const product=page.url()
      assert.match(new URL(product).pathname,/^\/catalog\/\d+$/)
      const saved=page.waitForResponse(r=>r.url()===product && r.request().method()==="POST")
      await raiseStock(page)
      assert.equal((await saved).status(),303)
      assert.equal(page.url(),product)
      writeFileSync(path,routes)
      address=await nextBuild()
      assert.equal((await page.goto(address+"/products")).status(),200)
      assert.equal((await page.goto(address+"/catalog")).status(),404)
    },shop,process.env)
  } finally {
    writeFileSync(path,routes)
  }
}

async function checkPostgresRestore(page,edit) {
  const [serve,dump,restore]=chapter("postgres-restore",3)
  if (!process.env.GRAIL_TEST_URL) return
  const env=shopEnv(pgshop)
  const visit=async (products,count)=>{
    await page.goto(products)
    await page.getByText("Enamel mug").click()
    await page.getByText(String(count),{exact:true}).waitFor()
  }
  await withShop(serve,products=>firstDelivery(page,products,pgshop,edit),pgshop,env)
  run(pgshop,dump,env)
  await withShop(serve,async products=>{
    await visit(products,3)
    await raiseStock(page)
  },pgshop,env)
  const setup=restore.replace("postgres:///pgshop_restore",'"$GUIDE_RESTORE_URL"')
  assert.notEqual(setup,restore)
  assert.ok(setup.endsWith(serve))
  await withShop(serve,products=>visit(products,3),pgshop,env,setup.slice(0,-serve.length))
  await withShop(serve,products=>visit(products,5),pgshop,env)
}

async function checkRecovery(page,serve,password) {
  const [backup,restore,resume]=chapter("backup",3)
  async function checkCount(products,count) {
    await page.goto(products)
    await page.getByText("Enamel mug").click()
    await page.getByText(String(count),{exact:true}).waitFor()
  }
  await withShop(serve,async products=>{
    await checkCount(products,8)
    run(shop,backup)
    await page.getByText("Edit product").click()
    if (new URL(page.url()).pathname==="/session/new") {
      await page.getByLabel("Email address").fill("seller@example.org")
      await page.getByLabel("Password").fill(password)
      await page.getByRole("button",{name:"Sign in"}).click()
    }
    await page.getByLabel(/Inventory count/i).fill("9")
    await page.getByText("Save product").click()
    await page.getByText("9",{exact:true}).waitFor()
  })
  for (const [script,count] of [[restore,8],[resume,9]]) {
    assert.ok(script.endsWith(serve))
    await withShop(serve,products=>checkCount(products,count),shop,process.env,script.slice(0,-serve.length))
  }
}

async function checkStockChannel(page,serve,password) {
  const [channel,route,install,notice,listener,sell,command,channelTest,testChannel]=chapter("stock-channel",9)
  for (const [dir,file,code] of [["web/channels","stock_channel.go",channel],["cmd/sell","main.go",sell]]) {
    mkdirSync(join(shop,dir))
    writeFileSync(join(shop,dir,file),code)
  }
  assert.match(run(shop,install),/already installed/)
  writeFileSync(join(shop,"web/assets/stock.js"),listener)
  const routes=join(shop,"web/routes.go")
  writeFileSync(routes,readFileSync(routes,"utf8")
    .replace("import (",'import (\n"example.com/shop/web/channels"\n"example.com/shop/web/controllers"')
    .replace("forms, err := registerResources",route+"\nforms, err := registerResources"))
  const show=join(shop,"web/views/session/show.html.grail")
  writeFileSync(show,readFileSync(show,"utf8")+"\n"+notice)
  run(shop,"go mod tidy && bin/grail lint && go test -count=1 ./...")
  writeFileSync(join(shop,"web/stock_test.go"),channelTest)
  run(shop,testChannel)
  // Sign-out must reach an idle socket, not only the next sale.
  const unchecked=channel.replace(/Check:\s+check,\n/,"")
  assert.notEqual(unchecked,channel)
  writeFileSync(join(shop,"web/channels/stock_channel.go"),unchecked)
  const open=spawnSync("sh",["-ec",testChannel],{cwd:shop,encoding:"utf8"})
  writeFileSync(join(shop,"web/channels/stock_channel.go"),channel)
  assert.equal(open.status,1,open.stderr)
  assert.match(open.stdout,/cabletest: read: .*deadline exceeded/)
  const missing=spawnSync("go",["run","./cmd/sell"],{cwd:shop,encoding:"utf8"})
  assert.equal(missing.status,1)
  assert.match(missing.stderr,/sale failed.*error="usage: sell PRODUCT_ID"/)
  await page.context().clearCookies()
  await withShop(serve,async products=>{
    const account=new URL("/session",products).href
    await page.goto(account)
    await page.getByLabel("Email address").fill("seller@example.org")
    await page.getByLabel("Password").fill(password)
    await page.getByRole("button",{name:"Sign in"}).click()
    await page.getByText("Watching sales").waitFor()
    const rails=process.env.GRAIL_RAILS_ROOT
    if (rails) {
      await page.route("**/assets/actioncable.esm.js",route=>route.fulfill({
        path:join(rails,"actioncable/app/assets/javascripts/actioncable.esm.js"),
        contentType:"text/javascript",
      }))
      await page.evaluate(async()=>{
        const {createConsumer}=await import("/assets/actioncable.esm.js")
        window.stockEvents=[]
        createConsumer("/cable").subscriptions.create("Stock",{
          connected(){window.stockEvents.push("connected")},
          received(id){window.stockEvents.push(id)},
          disconnected({willAttemptReconnect}){window.stockEvents.push({willAttemptReconnect})},
        })
      })
      await page.waitForFunction(()=>window.stockEvents.length>0)
      assert.deepEqual(await page.evaluate(()=>window.stockEvents),["connected"])
    }
    run(shop,command)
    await page.getByText("Sold product 1").waitFor()
    const second=await page.context().newPage()
    await second.goto(account)
    await second.getByText("Watching sales").waitFor()
    // Restore a page from browser history after pagehide closed its socket.
    await second.evaluate(()=>dispatchEvent(new PageTransitionEvent("pagehide",{persisted:true})))
    await second.getByText("Disconnected").waitFor()
    await second.evaluate(()=>dispatchEvent(new PageTransitionEvent("pageshow",{persisted:true})))
    await second.getByText("Watching sales").waitFor()
    await second.getByRole("button",{name:"Sign out"}).click()
    await second.getByLabel("Email address").waitFor()
    await page.getByText("Disconnected").waitFor({timeout:10000})
    if (rails) {
      await page.waitForFunction(()=>window.stockEvents.length>=3,null,{timeout:10000})
      assert.deepEqual(await page.evaluate(()=>window.stockEvents),["connected","1",{willAttemptReconnect:false}])
    }
    await second.close()
    await page.goto(products)
    await page.getByText("Enamel mug").click()
    await page.getByText("8",{exact:true}).waitFor()
  })
}

async function checkQuestions(create,generate,serve) {
  const [scaffold,cascade,migrate,pageData,declared,show,ask,removing,list,test,verify,
    live,field,declare,change,save,saveEdit,destroy,openFrame,closeFrame]=chapter("questions",20)
  const app=join(workspace,"questions")
  run(root,create.replaceAll(" ../shop",' "$QUESTIONS"'),{...process.env,QUESTIONS:app})
  run(app,generate+scaffold)
  const dir=join(app,"db/migrate")
  // An edit that no longer matches the generated file would test nothing.
  function edit(path,from,to) {
    const file=join(app,path)
    const source=readFileSync(file,"utf8")
    const changed=source.replace(from,typeof to==="function"?to:()=>to)
    assert.notEqual(changed,source,path)
    writeFileSync(file,changed)
  }
  function checkTests() {
    const output=run(app,verify)
    for (const name of ["TestProducts","TestQuestions","TestProductQuestions"]) assert.ok(output.includes("--- PASS: "+name+" ("),name)
  }
  const migration=readdirSync(dir).find(name=>name.endsWith("_create_questions.sql"))
  edit("db/migrate/"+migration,'REFERENCES "products" (id)',cascade.trim())
  run(app,migrate)
  const controller="web/controllers/questions/questions_controller.go"
  const products="web/controllers/products/products_controller.go"
  const template="web/views/products/show.html.grail"
  writeFileSync(join(app,"web/controllers/products/product_page.go"),pageData)
  edit(products,"import (",'import (\n"example.com/shop/domain/question"')
  edit(products,/\tshow := .*\n/,"")
  edit(products,/var productForms = .*\n/,line=>line+declared)
  edit(products,/func \(c \*ProductsController\) Show[^]*?\n}\n/,show)
  edit(products,"web.Methods[*ProductsController]{\n",line=>line+ask)
  edit(controller,/func \(c \*QuestionsController\) Destroy[^]*?\n}\n/,removing)
  writeFileSync(join(app,template),readFileSync(join(app,template),"utf8")+list)
  writeFileSync(join(app,"web/product_questions_test.go"),test)
  checkTests()
  const page=await browser.newPage()
  page.setDefaultTimeout(6000)
  const submit=async(page,author,body)=>{
    await page.getByLabel("Author").fill(author)
    await page.getByLabel("Body").fill(body)
    await page.getByRole("button",{name:"Ask"}).click()
  }
  let path
  await withServer("exec "+serve,async address=>{
    await page.goto(address+"/products/new")
    await page.getByLabel("Name").fill("Enamel mug")
    await page.getByLabel("Inventory count").fill("5")
    await page.getByRole("button",{name:"Save product"}).click()
    await page.getByText("No questions yet.").waitFor()
    path=new URL(page.url()).pathname
    await submit(page,"Ann","")
    await page.getByText("Body is required.").first().waitFor()
    assert.equal(await page.getByLabel("Author").inputValue(),"Ann")
    assert.equal(await page.getByRole("link",{name:"Edit product"}).getAttribute("href"),path+"/edit")
    await submit(page,"Ann","Dishwasher safe?")
    await page.waitForURL(address+path)
    await page.getByText("Dishwasher safe?").waitFor()
    await page.getByRole("status").filter({hasText:"Question posted."}).waitFor()
    await page.reload()
    assert.equal(await page.getByText("Question posted.").count(),0)
  },app,process.env)
  run(app,live)
  edit("web/streams/streams.go",/type Streams struct {[^]*?\n}/,"type Streams struct {\n*turbo.Streams[int64]\n"+field+"}")
  edit("web/streams/streams.go",/return s, nil\n/,declare)
  edit(products,/saved, err := f\.Save[^]*?\n\t?}\)\n/,save)
  edit(products,"import (",'import (\n"github.com/mbriggs/grail/record"')
  edit(controller,/_, err := domain\.Questions\.DestroyWhere.*\n/,destroy)
  const application="web/controllers/application_controller.go"
  edit(application,"import (",'import (\n"context"')
  writeFileSync(join(app,application),readFileSync(join(app,application),"utf8")+"\n"+change)
  edit(controller,/\trow, err := in\.Save\(.*\n/,saveEdit)
  if (!readFileSync(join(app,controller),"utf8").includes('"github.com/mbriggs/grail/record"')) edit(controller,"import (",'import (\n"github.com/mbriggs/grail/record"')
  edit(template,"<ul>\n",openFrame)
  edit(template,"</ul>\n",closeFrame)
  checkTests()
  await withServer("exec "+serve,async address=>{
    // Ann's rejected page has to stay live, and her draft has to survive.
    await page.goto(address+path)
    await submit(page,"Ann","")
    await page.getByText("Body is required.").first().waitFor()
    await page.locator("turbo-cable-stream-source[connected]").waitFor({state:"attached"})
    await page.getByLabel("Body").fill("Half a question")
    const other=await browser.newPage()
    await other.goto(address+path)
    await submit(other,"Bo","Oven safe?")
    await page.getByText("Oven safe?").waitFor()
    assert.equal(await page.getByLabel("Body").inputValue(),"Half a question")
    const row=other.getByRole("listitem").filter({hasText:"Oven safe?"})
    await row.getByRole("button",{name:"Delete"}).click()
    await page.getByText("Oven safe?").waitFor({state:"detached"})
    await other.getByLabel("Author").waitFor()
    assert.equal(new URL(other.url()).pathname,path)
    await other.close()
    await page.getByRole("button",{name:"Delete product"}).click()
    await page.waitForURL(address+"/products")
    await page.getByText("No records yet.").waitFor()
  },app,process.env)
  await page.close()
}

async function buildBlog(guide) {
  const [clone,install,create,scaffold,prepare,serve,show,article]=chapter("getting-started",8)
  const [auth,user,filters,...authors]=chapter("blog-authors",18)
  assert.equal(clone.trim(),"git clone https://github.com/mbriggs/grail.git\ncd grail")
  const blog=join(workspace,"blog")
  // Install into the workspace, never into the developer's own Go programs.
  process.env.GOBIN=join(workspace,"gobin")
  process.env.PATH=process.env.GOBIN+":"+process.env.PATH
  // With this flag a program can't tell where its source is.
  if (execFileSync("go",["env","GOFLAGS"],{cwd:root,encoding:"utf8"}).includes("-trimpath")) process.env.GRAIL_ROOT=root
  run(root,install)
  run(root,create.replaceAll(" ../blog",' "$BLOG"'),{...process.env,BLOG:blog})
  run(blog,scaffold+prepare)
  const controller=join(blog,"web/controllers/posts/posts_controller.go")
  const source=readFileSync(controller,"utf8")
  assert.ok(source.includes(show.trim()))
  const page=await browser.newPage()
  page.setDefaultTimeout(6000)
  const title=page.getByLabel("Title")
  const body=page.getByLabel("Body")
  const save=page.getByRole("button",{name:"Save post"})
  const edit=page.getByRole("link",{name:"Edit post"})
  const heading=page.locator("article h2")
  let path
  await withServer("exec "+serve,async address=>{
    await page.goto(address+"/posts")
    await page.getByText("No records yet.").waitFor()
    await page.getByText("New post").click()
    await body.fill("The herons are back.")
    await save.click()
    await page.getByText("Title is required.").first().waitFor()
    assert.equal(await body.inputValue(),"The herons are back.")
    await title.fill("Notes from the marsh")
    await save.click()
    await edit.waitFor()
    path=new URL(page.url()).pathname
    assert.equal(path,"/posts/1")
    await edit.click()
    await body.fill("<em>quiet</em>")
    const update=page.waitForResponse(r=>r.request().method()==="POST" && r.url()===address+path)
    await save.click()
    const response=await update
    assert.equal(response.status(),303)
    assert.equal(new URLSearchParams(response.request().postData()).get("_method"),"PATCH")
    await edit.waitFor()
    assert.equal((await page.goto(address+"/posts/98765")).status(),404)
    await page.goto(address+path)
    const file=join(blog,"web/views/posts/show.html.grail")
    writeFileSync(file,readFileSync(file,"utf8").replace(/<dl>[^]*?<\/dl>/,article.trim()))
    await page.reload()
    assert.equal(await heading.innerText(),"Notes from the marsh")
    assert.equal(await page.locator("article p").innerText(),"<em>quiet</em>")
  },blog,process.env)
  run(blog,auth)
  run(blog,"go mod tidy -diff")
  const password="a long password"
  execFileSync("sh",["-ec",user],{cwd:blog,input:password+"\n"})
  await withServer("exec "+serve,async (address,nextBuild)=>{
    await page.goto(address+path)
    await page.getByLabel("Email address").waitFor()
    writeFileSync(controller,source+"\n"+filters)
    address=await nextBuild()
    await page.goto(address+path)
    await heading.waitFor()
    await page.goto(address+"/posts")
    await page.getByText("Notes from the marsh").click()
    await edit.click()
    await page.getByLabel("Email address").fill("ada@example.org")
    await page.getByLabel("Password").fill(password)
    await page.getByRole("button",{name:"Sign in"}).click()
    await title.fill("Spring")
    await save.click()
    await heading.waitFor()
    const reader=await browser.newPage()
    await reader.goto(address+path)
    assert.equal(await reader.locator("article h2").innerText(),"Spring")
    await reader.goto(address+path+"/edit")
    await reader.getByLabel("Email address").waitFor()
    await reader.close()
  },blog,process.env)
  await page.close()
  // The testing guide starts from the blog at this point, so finish the tutorial in a copy.
  const finished=join(workspace,"finished/blog")
  cpSync(blog,finished,{recursive:true})
  await finishBlog(finished,authors,{chapter,browser,run,withServer})
  await guide.goto(origin+"/guides/shop")
}
