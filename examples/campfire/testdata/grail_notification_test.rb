# Run from the pinned Rails Campfire checkout with bundle exec ruby -Itest.
require File.expand_path("test/system/closing_notifications_test", Dir.pwd)

class ClosingNotificationsTest
  test "opening a room dismisses its notifications without a read broadcast" do
    PresenceChannel.any_instance.stubs(:broadcast_read_room)
    find("##{dom_id(rooms(:designers), :list)}").click
    assert_closed_notifications_for rooms(:designers)
  end
end
