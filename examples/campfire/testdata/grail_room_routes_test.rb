require "test_helper"

class GrailRoomRoutesTest < ActionDispatch::IntegrationTest
  test "message detail precedes bot history for reads only" do
    path = "/rooms/#{rooms(:watercooler).id}/messages/messages"
    post path, params: +"From a bot", headers: { "Authorization" => "Bearer #{users(:bender).bot_key}" }
    assert_response :created
    sign_in :david
    %i[get head].each do |method|
      error = assert_raises(ActiveRecord::RecordNotFound) { public_send(method, path) }
      assert_equal "Message", error.model
    end
  end

  test "stale room links redirect home without revealing membership" do
    sign_in :kevin
    private_room = rooms(:david_and_jason)
    assert_not users(:kevin).rooms.exists?(private_room.id)
    [ private_room.id, Room.maximum(:id) + 1, "missing" ].each do |id|
      [ "/rooms/#{id}", "/rooms/#{id}/@42" ].each do |path|
        get path
        assert_redirected_to root_url
        assert_equal "Room not found or inaccessible", flash[:alert]
      end
    end
  end

  test "room settings reject unavailable rooms with the same alert" do
    sign_in :kevin
    direct = rooms(:david_and_kevin)
    %w[opens closeds].each do |kind|
      path = "/rooms/#{kind}/#{direct.id}"
      get path
      assert_redirected_to root_url
      assert_equal "Room not found or inaccessible", flash[:alert]
      get "#{path}/edit"
      assert_redirected_to root_url
      assert_equal "Room not found or inaccessible", flash[:alert]
      patch path, params: { room: { name: "Changed" } }
      assert_redirected_to root_url
      assert_equal "Room not found or inaccessible", flash[:alert]
      assert_predicate direct.reload, :direct?
    end
  end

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

  test "room methods and overlapping paths match the Go router cases" do
    File.foreach(File.join(__dir__, "room-routes.txt")) do |line|
      method, path, expected, _pattern = line.split
      if expected == "-"
        assert_raises(ActionController::RoutingError, line) do
          Rails.application.routes.recognize_path(path, method: method)
        end
      else
        route = Rails.application.routes.recognize_path(path, method: method)
        assert_equal expected, route.values_at(:controller, :action).join("#"), line
      end
    end
  end
end
