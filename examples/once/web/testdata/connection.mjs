export async function cableConnection(page, action) {
  await page.evaluate(async action => {
    const {cable} = await import("/assets/turbo.min.js")
    const consumer = await cable.getConsumer()
    consumer[action]()
  },action)
  await page.locator("[data-connected]").waitFor({state:action === "connect" ? "attached" : "detached"})
}
