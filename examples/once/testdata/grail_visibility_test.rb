require "application_system_test_case"

class GrailVisibilityTest < ApplicationSystemTestCase
  test "returning after more than a minute refreshes messages and sidebar" do
    sign_in "jz@37signals.com"
    room = rooms(:designers)
    join_room room
    before = sidebar_request_count
    room.messages.create!(body: "While hidden", creator: users(:kevin), client_message_id: "hidden")

    execute_script <<~JS
      window.refreshes = 0
      addEventListener("refresh-room:visible", () => window.refreshes++)
      window.visibility = (value, time) => {
        Object.defineProperty(document, "visibilityState", { value, configurable: true })
        const now = Date.now
        Date.now = () => time
        try { document.dispatchEvent(new Event("visibilitychange", { bubbles: true })) }
        finally { Date.now = now }
      }
      visibility("hidden", 1)
      visibility("visible", 60001)
    JS
    assert_equal 0, evaluate_script("window.refreshes")
    assert_no_selector ".message__body", text: "While hidden", wait: 0

    execute_script 'visibility("hidden", 70000); visibility("visible", 130001)'
    assert_equal 1, evaluate_script("window.refreshes")
    assert_message_text "While hidden"
    page.document.synchronize do
      raise Capybara::ExpectationNotMet, "Missing sidebar refresh" unless sidebar_request_count > before
    end
  end
end
