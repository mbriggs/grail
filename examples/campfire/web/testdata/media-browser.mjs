import {createRequire} from "node:module"

const {chromium,firefox,webkit} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
export const engine = process.env.ONCE_MEDIA_BROWSER || "chromium"

export function launch() {
  switch (engine) {
    case "chromium": return chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
    case "firefox": return firefox.launch()
    case "webkit": return webkit.launch()
    default: throw new Error("Unknown media browser: "+engine)
  }
}
