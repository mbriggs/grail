import {Turbo, cable} from "@hotwired/turbo-rails"
import "controllers"
import "live"

// Links and forms load whole pages, except inside a <turbo-frame>. Remove this
// line to let Turbo Drive replace page contents without a reload. Scripts that
// set up a page on load then need to listen for "turbo:load".
Turbo.session.drive = false

// Import these from "application" in your other scripts.
export {Turbo, cable}
