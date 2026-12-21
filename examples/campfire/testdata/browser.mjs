import {createRequire} from "node:module"
import assert from "node:assert/strict"

const {chromium, firefox, webkit, request} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
export {request}

export function launch(options = {}) {
  return chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome", ...options})
}

// Selected scenarios also exercise media, editing and touch on other engines.
export const mediaEngine = process.env.ONCE_MEDIA_BROWSER || "chromium"

export function touchContext(browser) {
  assert.equal(browser.browserType().name(), mediaEngine, "touch reader must use the requested engine")
  // Firefox supports touch events but not Playwright's mobile viewport emulation.
  return browser.newContext({viewport:{width:390,height:844}, hasTouch:true, isMobile:mediaEngine !== "firefox"})
}

export function launchMedia() {
  switch (mediaEngine) {
    case "chromium": return launch()
    case "firefox": return firefox.launch()
    case "webkit": return webkit.launch()
    default: throw new Error("Unknown media browser: "+mediaEngine)
  }
}

// Keep decoding, playback events and the native media clock running without
// sending the fixtures' tones to the machine's speakers. Install before navigation.
export function mutePlayback(page) {
  return page.addInitScript(() => {
    const play = HTMLMediaElement.prototype.play
    HTMLMediaElement.prototype.play = function() {
      this.muted = true
      return play.call(this)
    }
  })
}
