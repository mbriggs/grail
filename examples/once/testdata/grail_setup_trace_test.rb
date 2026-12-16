require "test_helper"

class GrailSetupTraceTest < ActionDispatch::IntegrationTest
  test "new account to first message" do
    Account.destroy_all
    User.destroy_all
    Room.destroy_all
    trace = []
    get root_url
    2.times do
      trace << [response.status,URI(response.location).path]
      follow_redirect!
    end
    trace << [response.status]
    post first_run_url, params: { account: {name: "Other"}, user: { name: "Ada", email_address: "ada@example.org", password: "secret123456", role: "bot" } }
    trace << [response.status, URI(response.location).path]
    follow_redirect!
    room = Room.sole
    trace << [response.status, URI(response.location).path == room_path(room)]
    follow_redirect!
    trace << [response.status]
    post room_messages_url(room, format: :turbo_stream), params: {message: { body: "<strong>Hello</strong>", client_message_id: "123" }}
    trace << [response.status, response.media_type]
    puts [trace, Account.sole.name,User.sole.role,room.name,room.type,Membership.sole.involvement,Message.sole.plain_text_body].to_json
    assert_response :success
  end
end
