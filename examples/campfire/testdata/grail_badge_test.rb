require "application_system_test_case"

class GrailBadgeTest < ApplicationSystemTestCase
  test "the badge counts distinct unread rooms and clears on the last read" do
    sign_in "kevin@37signals.com"
    script = page.driver.browser.execute_cdp "Page.addScriptToEvaluateOnNewDocument", source: <<~JS
      navigator.setAppBadge = async n => document.body.dataset.badge = n
      navigator.clearAppBadge = async () => document.body.dataset.badge = 0
    JS
    join_room rooms(:hq)
    assert_selector "body[data-badge='0']"
    user = users(:kevin)
    stream = UnreadRoomsChannel.stream_name_for(user.id)
    shared = rooms(:designers)
    direct = rooms(:bender_and_kevin)
    [[shared, 1], [shared, 1], [direct, 2]].each do |room, count|
      ActionCable.server.broadcast stream, { roomId: room.id, at: Time.current.to_f }
      assert_selector "body[data-badge='#{count}']"
    end
    [shared, direct].each_with_index do |room, index|
      ActionCable.server.broadcast "user_#{user.id}_reads", { room_id: room.id, at: Time.current.to_f }
      assert_selector "body[data-badge='#{1 - index}']"
    end
  ensure
    page.driver.browser.execute_cdp("Page.removeScriptToEvaluateOnNewDocument", identifier: script.fetch("identifier")) if script
  end
end
