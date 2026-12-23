// Loads Playwright from the package directory in GRAIL_PLAYWRIGHT.
import {createRequire} from "node:module"
import {join} from "node:path"

// Resolve a relative path from the test's directory, not from this file.
const {chromium, firefox, webkit} = createRequire(join(process.cwd(), "test.js"))(process.env.GRAIL_PLAYWRIGHT)

// chromium, firefox or webkit
export const engine = process.env.GRAIL_BROWSER_ENGINE || "chromium"

function browserType(name) {
  switch (name) {
    case "chromium": return chromium
    case "firefox": return firefox
    case "webkit": return webkit
    default: throw new Error("Unknown GRAIL_BROWSER_ENGINE: " + name)
  }
}

function options(name) {
  return name === "chromium" ? {channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"} : {}
}

// Launches the selected engine, or connects to one that is already running.
// GRAIL_BROWSER_CHANNEL chooses the Chromium build and defaults to Chrome.
export function launchBrowser(name = engine) {
  const type = browserType(name)
  const endpoint = process.env.GRAIL_BROWSER_WS
  return endpoint && name === engine ? type.connect(endpoint) : type.launch(options(name))
}

// Starts a browser for several scripts to share through GRAIL_BROWSER_WS.
export function serveBrowser() {
  return browserType(engine).launchServer({...options(engine), host: "127.0.0.1"})
}
