require "test_helper"

class GrailRoomRoutesTest < ActionDispatch::IntegrationTest
  test "boosting and removing a boost both refresh direct room recency" do
    sign_in :david
    room = rooms(:david_and_jason)
    other = rooms(:david_and_kevin)
    message = room.messages.create!(creator: users(:jason), body: "Hello")
    other.update_column(:updated_at, 1.day.ago)
    unread = room.memberships.pluck(:user_id, :unread_at).to_h
    check = -> {
      room.update_column(:updated_at, 2.days.ago)
      assert_equal other, users(:david).memberships.with_direct_rooms.first.room
    }
    check.call
    post message_boosts_url(message), params: { boost: { content: "Thanks" } }
    assert_redirected_to message_boosts_url(message)
    assert_equal room, users(:david).memberships.with_direct_rooms.first.room
    check.call
    delete message_boost_url(message, message.boosts.sole, format: :turbo_stream)
    assert_response :success
    assert_equal room, users(:david).memberships.with_direct_rooms.first.room
    assert_equal unread, room.memberships.pluck(:user_id, :unread_at).to_h
  end

  test "admin live append matches member history" do
    host! "once.campfire.test"
    sign_in :david
    room = rooms(:designers)
    post room_messages_url(room, format: :turbo_stream), params: {
      message: { body: "Shared card", client_message_id: 123, creator_id: users(:jz).id, imported: true }
    }
    assert_response :success
    message = room.messages.order(:id).last
    assert_equal users(:david), message.creator
    assert_equal "123", message.client_message_id.to_s
    assert_equal message.created_at, memberships(:jz_designers).reload.unread_at
    message_id = message.id
    selector = "#message_#{message_id}"
    live = css_select(selector).sole
    assert_includes live.text, "Shared card"
    assert_not_includes live.to_html, "authenticity_token"
    get room_messages_url(room)
    assert_response :success
    tag = response.headers.fetch("ETag")
    sign_in :jz
    assert_not users(:jz).administrator?
    get room_messages_url(room)
    assert_response :success
    assert_equal live.to_html, css_select(selector).sole.to_html
    get room_message_url(room, message_id)
    assert_response :success
    assert_equal live.to_html, css_select(".message").sole.to_html
    get room_messages_url(room), headers: { "If-None-Match" => tag }
    assert_response :not_modified
    assert_empty response.body

    users(:david).update!(name: "Renamed author")
    get room_messages_url(room), headers: { "If-None-Match" => tag }
    assert_response :success
    assert_select "#{selector} .message__author", text: "Renamed author"
    fresh = response.headers.fetch("ETag")
    assert_not_equal tag, fresh

    room.memberships.find_by!(user: users(:jz)).destroy!
    assert_raises(ActiveRecord::RecordNotFound) do
      get room_messages_url(room), headers: { "If-None-Match" => fresh }
    end
  end

  test "a rotated phone photo reserves portrait space before the preview loads" do
    sign_in :david
    room = rooms(:designers)
    root = ENV.fetch("GRAIL_RAILS_ROOT", Rails.root.join("../rails"))
    path = File.join(root, "activestorage/test/fixtures/files/racecar_rotated.jpg")
    photo = Rack::Test::UploadedFile.new(path, "image/jpeg")
    post room_messages_url(room, format: :turbo_stream), params: { message: { attachment: photo, client_message_id: 999 } }
    assert_response :success
    message = room.messages.find_by!(client_message_id: 999)
    assert_equal Digest::SHA256.file(path).hexdigest, Digest::SHA256.hexdigest(message.attachment.download)
    preview = Vips::Image.new_from_buffer(message.attachment.representation(:thumb).download, "")
    assert_equal [533, 800], [preview.width, preview.height]
    get room_message_url(room, message)
    assert_response :success
    assert_select "img.message__attachment", count: 1 do |images|
      assert_equal [533, 800], %w[width height].map { |attr| images.first[attr].to_f.round }
    end
  end

  test "closing a room retains read state and grants each new member once" do
    sign_in :david
    room = rooms(:pets)
    david = memberships(:david_pets)
    david.update!(involvement: "nothing", unread_at: 1.hour.ago)
    unread = david.reload.unread_at
    kevin = users(:kevin)
    assert_not room.users.exists?(kevin.id)

    put rooms_closed_url(room), params: { room: { name: "Private" }, user_ids: [david.user_id, kevin.id, kevin.id] }
    assert_redirected_to room_url(room)
    assert_equal [david.user_id, kevin.id].sort, room.memberships.order(:user_id).pluck(:user_id)
    assert_equal "nothing", david.reload.involvement
    assert_equal unread, david.unread_at
    assert_equal "mentions", room.memberships.find_by!(user: kevin).involvement

    put rooms_closed_url(room), params: { room: { name: "Renamed" }, user_ids: [david.user_id, User.maximum(:id) + 1] }
    assert_redirected_to room_url(room)
    assert_equal "Renamed", Room.find(room.id).name
    assert_equal [david.user_id], room.memberships.pluck(:user_id)

    put rooms_closed_url(room), params: { room: { name: "Empty" } }
    assert_redirected_to room_url(room)
    assert_empty room.memberships.reload
  end

  test "permalink keeps both neighbors and their boosts in creation order" do
    sign_in :david
    room = rooms(:designers)
    authors = [users(:david), users(:jz)]
    start = 1.day.from_now
    posts = 84.downto(0).map do |i|
      room.messages.create!(creator: authors[i % 2], body: "Post #{i}", created_at: start + i.seconds, imported: true)
    end.reverse
    [1, 2, 42, 82, 83].each do |i|
      authors.reverse_each.with_index do |author, j|
        posts[i].boosts.create!(booster: author, content: "Hi", created_at: start - j.seconds)
      end
    end
    get room_at_message_path(room, posts[42])
    assert_response :success
    cards = css_select(".message[data-message-id]")
    assert_equal posts[2..82].map(&:id), cards.map { |card| card["data-message-id"].to_i }
    [2, 42, 82].each do |i|
      boosts = cards[i - 2].css(".boost")
      assert_equal authors.map(&:id), boosts.map { |boost| boost["data-boost-delete-booster-id-value"].to_i }
    end
    get room_messages_url(room, before: posts[42])
    assert_response :success
    tag = response.headers.fetch("ETag")
    assert_equal posts[2..41].map(&:id), css_select(".message[data-message-id]").map { |card| card["data-message-id"].to_i }
    get room_messages_url(room, after: posts[42]), headers: { "If-None-Match" => tag }
    assert_response :success
    assert_not_equal tag, response.headers.fetch("ETag")
    assert_equal posts[43..82].map(&:id), css_select(".message[data-message-id]").map { |card| card["data-message-id"].to_i }
    posts[42].destroy!
    get room_at_message_path(room, posts[42])
    assert_response :success
    assert_equal posts.last(40).map(&:id), css_select(".message[data-message-id]").map { |card| card["data-message-id"].to_i }
  end

  test "authenticate before lookup and scope the message to its room" do
    host! "once.campfire.test"
    path = "/rooms/bad/messages/bad/edit"
    get path
    assert_redirected_to new_session_url
    cookies[:session_token] = "expired"
    get path
    assert_redirected_to new_session_url
    sign_in :david
    assert_raises(ActiveRecord::RecordNotFound) { get path }
    room = rooms(:watercooler)
    message = rooms(:designers).messages.create!(creator: users(:david), body: "Wrong room")
    assert_raises(ActiveRecord::RecordNotFound) { get edit_room_message_url(room, message) }
    get edit_room_message_url(message.room, message)
    assert_response :success
  end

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
