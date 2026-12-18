require "test_helper"

# Force a single failed presentation without changing the message or its index.
module BrokenPresentation
  private
    def text_message_presentation(content)
      raise "cannot render" if content.to_s.include?("brokenitem")
      super
    end
end
MessagesHelper.prepend(BrokenPresentation)

class GrailPresentationTest < ActionDispatch::IntegrationTest
  test "one failed presentation preserves its neighbors and controls" do
    host! "once.campfire.test"
    sign_in :david
    room = rooms(:designers)
    messages = %w[beforeitem brokenitem afteritem].map do |text|
      room.messages.create!(creator: users(:david), body: "Batchtest #{text}")
    end
    [room_messages_url(room), room_url(room), searches_url(q: "Batchtest")].each do |path|
      get path
      assert_response :success
      assert_includes response.body, "beforeitem"
      assert_includes response.body, "afteritem"
      assert_not_includes response.body, "brokenitem"
    end
    get room_message_url(room, messages.second)
    assert_response :success
    assert_not_includes response.body, "brokenitem"
    assert_select "#presentation_message_#{messages.second.id}", text: ""
    get edit_room_message_url(room, messages.second)
    assert_response :success
    assert_select "button[type=submit]"
  end
end
