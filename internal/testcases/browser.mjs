import {createRequire} from "node:module"

const {chromium, firefox, webkit} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)

export async function launchBrowser() {
  const engine = process.env.GRAIL_BROWSER_ENGINE || "chromium"
  switch (engine) {
    case "chromium": return chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
    case "firefox": return firefox.launch()
    case "webkit": return webkit.launch()
    default: throw new Error("Unknown GRAIL_BROWSER_ENGINE: " + engine)
  }
}
