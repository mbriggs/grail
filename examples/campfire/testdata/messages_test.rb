require "test_helper"

class GrailMessagesTest < ActionDispatch::IntegrationTest
  test "nested message routes and message lifecycle" do
    routes = Rails.application.routes
    assert_equal "messages", routes.recognize_path("/rooms/opens/messages")[:controller]
    assert_equal "index", routes.recognize_path("/rooms/1/messages", method: :head)[:action]
    assert_equal "new", routes.recognize_path("/rooms/opens/new")[:action]
    assert_equal "43", routes.recognize_path("/rooms/1/@43")[:message_id]
    sign_in :david
    post rooms_closeds_url, params: {room: {name: "Trace"}, user_ids: [users(:david).id, users(:jz).id]}
    room = Room.last
    steps = []
    get room_messages_url(room)
    steps << response.status
    post room_messages_url(room, format: :turbo_stream), params: {message: {body: "Fish AND chips"}}
    assert_response :success
    message = room.messages.last
    unread = room.memberships.find_by!(user: users(:jz)).unread?
    count = room.reload.messages_count
    sign_in :jz
    patch room_message_url(room, message), params: {message: {body: "Denied"}}
    steps << response.status
    delete room_message_url(room, message)
    steps << response.status
    sign_in :david
    patch room_message_url(room, message), params: {message: {body: "Revised"}}
    steps << response.status
    get room_message_url(room, message)
    steps << response.status
    matches = room.messages.search("Revised").count
    delete room_message_url(room, message)
    assert_response :success
    result = {steps: steps, unread: unread, count: count, matches: matches, remaining: room.reload.messages_count}
    File.write(ENV.fetch("GRAIL_MESSAGES_TRACE"), JSON.pretty_generate(result) + "\n")
  end
end
