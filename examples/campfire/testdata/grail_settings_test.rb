require "application_system_test_case"

class GrailSettingsTest < ApplicationSystemTestCase
  test "saving one account switch preserves the other three" do
    sign_in "david@37signals.com"
    visit edit_account_path
    keys = %w[restrict_room_creation_to_administrators voice_notes_enabled restrict_custom_emoji_to_administrators verify_email_addresses]
    expected = [false, true, false, false]
    keys.each_with_index do |key, index|
      switch = "form:has(input[name='account[settings][#{key}]'])"
      assert_equal expected[index], find("#{switch} input[type=checkbox]", visible: :all).checked?
      find("#{switch} label").click
      expected[index] = !expected[index]
      assert_selector "#{switch} input[type=hidden][value='#{!expected[index]}']", visible: :all
      assert_equal expected[index], find("#{switch} input[type=checkbox]", visible: :all).checked?
      settings = accounts(:signal).reload.settings
      assert_equal expected, keys.map { |name| settings.public_send("#{name}?") }
    end
  end

  test "dismissing Share leaves the invitation ready for a retry" do
    sign_in "david@37signals.com"
    browser = page.driver.browser
    script = browser.execute_cdp "Page.addScriptToEvaluateOnNewDocument", source: <<~JS
      navigator.canShare = () => true
      navigator.share = async data => {
        if (!window.cancelled) {
          window.cancelled = true
          throw new DOMException("Cancelled", "AbortError")
        }
        window.shared = data.url
      }
    JS
    visit edit_account_path
    button = find_button "Share join link"
    bounds = -> { button.evaluate_script("this.getBoundingClientRect().toJSON()") }
    initial = bounds.call
    button.click
    assert evaluate_script("window.cancelled")
    assert_equal initial, bounds.call
    click_on "Share join link"
    assert_equal find("#invite_url").value, evaluate_script("window.shared")
  ensure
    browser.execute_cdp "Page.removeScriptToEvaluateOnNewDocument", identifier: script.fetch("identifier") if script
  end
end
