require "test_helper"

class GrailRoomRoutesTest < ActionDispatch::IntegrationTest
  test "message routes precede room namespaces" do
    {
      "/rooms/opens/messages"      => ["messages", "index", "opens", nil],
      "/rooms/opens/messages/edit" => ["messages", "show", "opens", "edit"],
      "/rooms/opens/1"             => ["rooms/opens", "show", nil, "1"],
      "/rooms/1/messages"          => ["messages", "index", "1", nil]
    }.each do |path, expected|
      route = Rails.application.routes.recognize_path(path, method: :get)
      assert_equal expected, route.values_at(:controller, :action, :room_id, :id), path
    end
  end
end
