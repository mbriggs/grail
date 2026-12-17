require "application_system_test_case"

class GrailSoundBrowserTest < ApplicationSystemTestCase
  test "play a live sound and replay on request, skip history" do
    sign_in "jz@37signals.com"
    room = rooms(:designers)
    page.driver.browser.execute_cdp "Page.addScriptToEvaluateOnNewDocument", source: <<~JS
      window.attempts = []
      HTMLMediaElement.prototype.play = function() {
        window.attempts.push(this.src)
        document.body.dataset.played = window.attempts.length
        return Promise.resolve()
      }
    JS
    join_room room
    fill_in_rich_text_area "message_body", with: "/play bell"
    click_on "send"
    assert_selector ".sound", text: "🔔"
    # The HTTP response and broadcast each append the same sound.
    assert_selector "body[data-played='2']"
    assert_match /bell.*\.mp3/, evaluate_script("window.attempts[0]")
    find(".sound button").click
    assert_selector "body[data-played='3']"
    join_room room
    assert_selector ".sound", text: "🔔"
    assert_equal [], evaluate_script("window.attempts")
  end
end
