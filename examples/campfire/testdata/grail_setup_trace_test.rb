require "test_helper"

class GrailSetupTraceTest < ActionDispatch::IntegrationTest
  test "first message survives sign-out and a failed sign-in" do
    Account.destroy_all
    User.destroy_all
    Room.destroy_all

    get root_url
    assert_redirected_to new_session_url, status: :found
    follow_redirect!
    assert_redirected_to first_run_url, status: :found
    follow_redirect!
    assert_response :ok

    credentials = { email_address: "ada@example.org", password: "secret123456" }
    post first_run_url, params: { account: { name: "Other" }, user: credentials.merge(name: "Ada", role: "bot") }
    assert_redirected_to root_url, status: :found
    follow_redirect!
    room = Room.sole
    assert_redirected_to room_url(room), status: :found
    follow_redirect!
    assert_response :ok
    assert_equal "Campfire", Account.sole.name
    assert_equal "administrator", User.sole.role
    assert_equal "All Talk", room.name
    assert_equal "Rooms::Open", room.type
    assert_equal "mentions", Membership.sole.involvement

    post room_messages_url(room), params: { message: { body: "<strong>Hello</strong>", client_message_id: "123" } },
      headers: { "Accept" => "text/vnd.turbo-stream.html" }
    assert_response :ok
    assert_equal "text/vnd.turbo-stream.html", response.media_type
    assert_equal "Hello", Message.sole.plain_text_body

    delete session_url
    assert_redirected_to root_url, status: :found
    get new_session_url
    assert_response :ok
    post session_url, params: credentials.merge(password: "wrong")
    assert_response :unauthorized
    post session_url, params: credentials
    assert_redirected_to root_url, status: :found
    follow_redirect!
    assert_redirected_to room_url(room), status: :found
    follow_redirect!
    assert_response :ok
    assert_select "strong", text: "Hello", count: 1
  end
end
