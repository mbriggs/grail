const {launchBrowser} = await import(process.env.GRAIL_BROWSER_MODULE)
const address = process.argv[2]
const other = address.replace("127.0.0.1", "localhost")
const browser = await launchBrowser()
try {
  const page = await browser.newPage()
  await page.goto(address + "/page?typed")
  if (await page.getByText("A mug").count() !== 500) throw new Error("the page didn't arrive whole")
  await page.evaluate(() => fetch("/page?link").then(response => response.text()))
  // Another site guesses, by a fetch and by a frame.
  await page.goto(other + "/short")
  await page.evaluate(url => fetch(url, {mode: "no-cors"}).then(() => {}), address + "/page?fetch")
  await page.evaluate(url => new Promise(done => {
    const frame = document.createElement("iframe")
    frame.onload = done
    frame.src = url
    document.body.append(frame)
  }), address + "/page?frame")
} finally {
  await browser.close()
}
