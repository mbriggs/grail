import {createRequire} from "node:module"

const {chromium, firefox, webkit, request} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
export {request}

export function launch(options = {}) {
  return chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome", ...options})
}

// Selected scenarios also exercise media, editing and touch on other engines.
export const mediaEngine = process.env.ONCE_MEDIA_BROWSER || "chromium"

export function launchMedia() {
  switch (mediaEngine) {
    case "chromium": return launch()
    case "firefox": return firefox.launch()
    case "webkit": return webkit.launch()
    default: throw new Error("Unknown media browser: "+mediaEngine)
  }
}
