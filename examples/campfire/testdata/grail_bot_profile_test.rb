require "test_helper"

class GrailBotProfileTest < ActionDispatch::IntegrationTest
  [:david, :kevin].each do |viewer|
    test "#{viewer} can ping an active bot but not a departed one" do
      sign_in viewer
      bot = users(:bender)
      get user_url(bot)
      assert_response :ok
      assert_select "form[action=?]", rooms_directs_path(user_ids: [bot.id])
      assert_select "fieldset, a[href^='mailto:'], form[action*='/ban']", count: 0

      post rooms_directs_url, params: { user_ids: [bot.id] }
      assert_response :redirect
      room = Rooms::Direct.find(URI(response.location).path.split("/").last)
      assert_equal [users(viewer).id, bot.id].sort, room.user_ids.sort

      bot.deactivate
      get user_url(bot)
      assert_response :ok
      assert_includes response.body, "Bender Bot is no longer on this account"
      assert_select "section.panel form", count: 0
    end
  end
end
