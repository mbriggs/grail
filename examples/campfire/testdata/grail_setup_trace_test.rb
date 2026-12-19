require "test_helper"

class GrailSetupTraceTest < ActionDispatch::IntegrationTest
  test "preview title on an unsupported browser" do
    old = "Mozilla/5.0 (iPhone; CPU iPhone OS 16_0 like Mac OS X) AppleWebKit/605.1.15 Version/16.0 Mobile/15E148 Safari/604.1"
    {
      "facebookexternalhit/1.1 Twitterbot/1.0" => "Campfire",
      "FACEBOOKEXTERNALHIT/1.1 twitterbot/1.0" => "Campfire",
      "Twitterbot/1.0" => "Unsupported browser",
      "facebookexternalhit/1.1" => "Unsupported browser",
      "(facebookexternalhit/1.1 Twitterbot/1.0)" => "Sign in"
    }.each do |suffix, title|
      get new_session_url, env: { "HTTP_USER_AGENT" => "#{old} #{suffix}" }
      assert_response :success
      assert_select "title", text: title
      assert_select "h1", text: /Upgrade to a supported web browser/, count: title == "Sign in" ? 0 : 1
    end
  end

  test "a bio edit leaves unchanged credentials out of the update" do
    user = users(:david)
    sign_in :david
    updates = []
    record = -> (*args) do
      sql = args.last[:sql]
      updates << sql if sql.match?(/UPDATE "users" SET/)
    end
    ActiveSupport::Notifications.subscribed(record, "sql.active_record") do
      put user_profile_url, params: { user: { bio: "Sailing", email_address: user.email_address, password: "" } }
    end
    assert_redirected_to user_profile_url
    assert_equal "Sailing", user.reload.bio
    assert_equal 1, updates.size
    assert_includes updates.first, '"bio"'
    refute_match(/"password_digest"|"email_address"|"name"/, updates.first)
    follow_redirect!
    assert_select 'input[name="user[name]"][data-1p-ignore="true"]'
  end

  test "link requests show a one-shot checkmark alongside the confirmation" do
    account = accounts(:signal)
    account.update!(settings: { verify_email_addresses: true })
    [session_password_resets_url, join_email_verification_url(account.join_code)].each do |endpoint|
      post endpoint, params: { email_address: "new@example.org" }
      follow_redirect!
      assert_select ".flash img[src*=check]", count: 1
      assert_select "form p", text: /Check your email/
      get request.path
      assert_select ".flash", count: 0
      assert_select "form p", text: /We'll email you/
    end
  end

  test "rejected sign-in retains only the email on both responses" do
    credentials = { email_address: "a&b@example.org", password: "never redisplay" }
    SessionsController.cache_store.stubs(:increment).returns(10, 11)
    [:unauthorized, :too_many_requests].each do |status|
      post session_url, params: credentials
      assert_response status
      assert_select "input[name=email_address]" do |fields|
        assert_equal credentials[:email_address], fields.first["value"]
      end
      assert_select "[role=alert]", text: "Too many requests or unauthorized."
      assert_not_includes response.body, credentials[:password]
    end
  end

  test "a profile form left open across logout cannot change the user" do
    sign_in :david
    get user_profile_url
    assert_response :ok
    delete session_url
    assert_redirected_to root_url
    assert_no_changes -> { users(:david).reload.bio } do
      patch user_profile_url, params: { user: { bio: "Stale edit" } }
      assert_redirected_to new_session_url
    end
  end

  test "reset links follow the password salt across an email address change" do
    user = users(:david)
    link = session_password_reset_url(user.password_reset_token)
    get link
    assert_response :ok
    user.update!(email_address: "new@example.org")
    get link
    assert_response :ok
    patch link, params: { password: "a different password" }
    assert_redirected_to root_url
    assert user.reload.authenticate("a different password")
    get link
    assert_redirected_to new_session_password_reset_url
  end

  [:reset, :transfer].each do |link|
    test "return after following a #{link} link in the same browser" do
      user = users(:david)
      target = room_url(rooms(:designers)) + "?tab=one%20two&filter=all"
      get target
      assert_redirected_to new_session_url
      if link == :reset
        patch session_password_reset_url(user.password_reset_token), params: { password: "another secret123456" }
      else
        put session_transfer_url(user.transfer_id)
      end
      assert_redirected_to target
      put session_transfer_url(user.reload.transfer_id)
      assert_redirected_to root_url
    end
  end

  [false, true].each do |background|
    test "return after a failed sign-in with background request #{background}" do
      target = edit_account_url + "?section=style&tab=one%20two"
      get target
      assert_redirected_to new_session_url
      follow_redirect!
      assert_response :ok
      post session_url, params: { email_address: users(:david).email_address, password: "wrong" }
      assert_response :unauthorized
      if background
        get room_url(rooms(:designers))
        assert_redirected_to new_session_url
      end
      post session_url, params: { email_address: users(:david).email_address, password: "secret123456" }
      assert_redirected_to background ? room_url(rooms(:designers)) : target
    end
  end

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

  test "a forwarded sign-in records the client and preserves the public invitation port" do
    host! "www.example.com:8443"
    env = {
      "REMOTE_ADDR" => "10.20.1.1", "HTTP_X_FORWARDED_PROTO" => "https",
      "HTTP_X_FORWARDED_FOR" => "198.51.100.100, 192.0.2.9, 10.1.2.3"
    }
    assert_difference("Session.count", 1) do
      post "/session", params: { email_address: users(:david).email_address, password: "secret123456" }, env: env
    end
    assert_equal "192.0.2.9", users(:david).sessions.order(:id).last.ip_address
    get "/account/edit", env: env
    assert_response :ok
    assert_includes response.body, "https://www.example.com:8443/join/#{accounts(:signal).join_code}"
  end
end
