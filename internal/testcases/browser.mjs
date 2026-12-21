import {createRequire} from "node:module"

const {chromium, firefox, webkit} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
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

export function launchBrowser(name = engine) {
  const type = browserType(name)
  const endpoint = process.env.GRAIL_BROWSER_WS
  return endpoint && name === engine ? type.connect(endpoint) : type.launch(options(name))
}

export function serveBrowser() {
  return browserType(engine).launchServer({...options(engine), host: "127.0.0.1"})
}
