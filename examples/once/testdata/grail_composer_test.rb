require "application_system_test_case"

class GrailComposerTest < ApplicationSystemTestCase
  test "a failed send keeps the formatting of the submitted message" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    type_in_composer "Lost ~~reply~~ here"
    page.driver.browser.network_conditions = { offline: true, latency: 0, throughput: 0 }
    click_on "send"
    assert_selector ".message--failed .lexxy-content s", text: "reply"
  ensure
    page.driver.browser.delete_network_conditions
  end

  test "plain up edits my last message even after the composer loses focus" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    page.execute_script("document.activeElement.blur()")
    page.send_keys [:shift, :up]
    assert_no_selector ".message__body-content--editing"
    page.send_keys :up
    assert_edit_editor_text "Third time's a charm."
  end

  test "focus gives a narrow composer more room and the desktop toolbar opens below the draft" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    page.driver.browser.execute_cdp "Emulation.setDeviceMetricsOverride", width: 390, height: 844, deviceScaleFactor: 1, mobile: false
    page.execute_script("document.activeElement.blur()")
    assert_selector ".composer__context-btn"
    assert_selector ".composer__input-hint"
    assert_no_selector ".composer__rich-text-btn"
    width = composer_editor.rect.width
    type_in_composer "Still writing this"
    assert_no_selector ".composer__context-btn"
    assert_no_selector ".composer__input-hint"
    assert_operator composer_editor.rect.width, :>, width
    assert_selector ".composer__attachment-btn"
    assert_selector ".composer__record-btn"

    page.driver.browser.execute_cdp "Emulation.clearDeviceMetricsOverride"
    assert_selector ".composer__context-btn"
    find(".composer__rich-text-btn").click
    assert_selector "#composer lexxy-toolbar" do |toolbar|
      toolbar.find("button", match: :first).rect.y > composer_editor.rect.y
    end
    assert_composer_text "Still writing this"
  end
end
