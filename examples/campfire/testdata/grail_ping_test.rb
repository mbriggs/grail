require "application_system_test_case"

class GrailPingTest < ApplicationSystemTestCase
  test "enter prefers a matching first name over an earlier surname" do
    users(:david).update!(name: "Alex Jason")
    sign_in "kevin@37signals.com"
    visit new_rooms_direct_url
    input = find("#ping_people")
    input.send_keys("Jas")
    assert_selector "suggestion-option", text: "Alex Jason"
    assert_equal ["Jason", "Alex Jason"], all("suggestion-option").map { |option| option.text.strip }
    input.send_keys(:enter)
    assert_selector "select[name='user_ids[]'] option:checked[value='#{users(:jason).id}']", visible: :all
  end

  test "a sidebar refresh preserves the live picker until deliberate cancellation" do
    sign_in "kevin@37signals.com"
    join_room rooms(:hq)
    find("a.direct__new").click
    input = find("#ping_people")
    input.send_keys("Jas")
    find("suggestion-option", text: "Jason").click
    assert_selector ".autocomplete__pill", text: "Jason"
    input.send_keys("Dav")
    assert_equal "Dav", input.value
    execute_script <<~JS
      const frame = document.getElementById("user_sidebar")
      frame.addEventListener("turbo:frame-load", event => {
        if (event.target === frame) frame.dataset.refreshed = "yes"
      })
      frame.reload()
    JS
    assert_selector "#user_sidebar[data-refreshed=yes]"
    assert_current_path room_path(rooms(:hq))
    assert_selector ".autocomplete__pill", text: "Jason"
    assert_equal "Dav", find("#ping_people").value
    find("a", text: "Cancel changes").click
    assert_selector "a.direct__new"
    assert_no_selector "#ping_people"
  end
end
