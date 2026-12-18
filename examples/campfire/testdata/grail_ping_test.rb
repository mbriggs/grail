require "application_system_test_case"

class GrailPingTest < ApplicationSystemTestCase
  test "ping settings show retained participants and identify self pings" do
    sign_in "kevin@37signals.com"
    other = users(:david)
    room = rooms(:david_and_kevin)
    other.ban
    check_settings room, "David"
    other.unban
    other.deactivate
    check_settings room, "David"
    self_ping = Rooms::Direct.create_for({ creator: users(:kevin) }, users: [users(:kevin)])
    check_settings self_ping, "Kevin"
  end

  test "group settings leave out the viewer" do
    sign_in "kevin@37signals.com"
    viewer, first, second = users(:kevin, :david, :jason)
    first.update!(name: "Mary Ann Lee")
    second.update!(name: "Давид")
    room = Rooms::Direct.create_for({ creator: viewer }, users: [viewer, first, second])
    first.ban
    browser = page.driver.browser
    [1280, 375].each do |width|
      browser.execute_cdp "Emulation.setDeviceMetricsOverride", width: width, height: 844, deviceScaleFactor: 1, mobile: false
      visit edit_rooms_direct_path(room)
      assert_equal ["Mary Ann Lee", "Давид"].sort, all(".member strong", count: 2).map(&:text).sort
      assert_title "Edit settings for #{room.users.without(viewer).pluck(:name).to_sentence}", exact: true
      browser.save_screenshot("#{ENV['ONCE_CAPTURE']}settings-#{width}.png") if ENV["ONCE_CAPTURE"]
    end
  ensure
    page.driver.browser.execute_cdp "Emulation.clearDeviceMetricsOverride"
  end

  test "both recipients see their own ping label without leaving the room" do
    recipients = %w[david jason]
    recipients.each do |name|
      using_session(name) do
        sign_in "#{name}@37signals.com"
        join_room rooms(:hq)
      end
    end

    sign_in "kevin@37signals.com"
    visit new_rooms_direct_url
    recipients.each do |name|
      find("#ping_people").send_keys(name)
      find("suggestion-option", text: name.capitalize).click
      assert_selector "select[name='user_ids[]'] option:checked[value='#{users(name.to_sym).id}']", visible: :all
      assert_no_selector "suggestion-option"
    end
    find("button[type=submit]").click
    assert_selector "a.direct__new"
    room = Rooms::Direct.find(current_path.split("/").last)
    assert_current_path room_path(room)
    recipients.each do |name|
      using_session(name) do
        link = find("a.direct[href='#{room_path(room)}']")
        assert_current_path room_path(rooms(:hq))
        initials = link.find(".direct__author").text.delete_prefix("Ping with").strip.split("+")
        assert_equal name == "david" ? %w[J K] : %w[D K], initials.sort
      end
    end
  end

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

  private
    def check_settings(room, name)
      visit edit_rooms_direct_path(room)
      assert_title "Edit settings for #{name}", exact: true
      assert_selector ".directs--edit .member", count: 1
      assert_selector ".member strong", exact_text: name
      dismiss_confirm(/delete this ping and all messages/i) { find("button[aria-label='Delete Ping']").click }
      assert_current_path edit_rooms_direct_path(room)
    end
end
