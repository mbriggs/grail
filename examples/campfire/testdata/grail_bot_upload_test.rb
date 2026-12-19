require "test_helper"

class GrailBotUploadTest < ActionDispatch::IntegrationTest
  test "file editor skips an imported caption and checks administration" do
    host! "once.campfire.test"
    sign_in :david
    room = rooms(:designers)
    post room_messages_url(room, format: :turbo_stream),
      params: { message: { attachment: fixture_file_upload("moon.jpg", "image/jpeg"), body: "Hidden" } }
    assert_response :success
    message = Message.last
    message.rich_text_body.update_column(:body, "<div>" * 110 + "broken" + "</div>" * 110)
    [room_message_url(room, message), room_messages_url(room), room_url(room), searches_url(q: "Hidden")].each do |url|
      get url
      assert_response :success
      assert_includes response.body, "moon.jpg", url
      assert_not_includes response.body, ">broken<", url
    end
    path = edit_room_message_url(room, message)
    get path
    assert_response :success
    assert_select "button[type=submit]"
    assert_select "textarea", count: 0
    sign_in :jz
    get path
    assert_response :forbidden
  end

  test "only an explicit empty attachment clears a message file" do
    host! "once.campfire.test"
    sign_in :david
    room = rooms(:watercooler)
    post room_messages_url(room, format: :turbo_stream),
      params: { message: { attachment: fixture_file_upload("moon.jpg", "image/jpeg"), body: "Original" } }
    assert_response :success
    message = Message.last
    path = room_message_url(room, message)
    patch path, params: { message: { body: "Edited" } }
    assert_response :redirect
    assert message.reload.attachment?

    # Send the empty browser picker on the wire so Rack parses filename="".
    parts = ["--Test", 'Content-Disposition: form-data; name="message[body]"', "", "Multipart",
      "--Test", 'Content-Disposition: form-data; name="message[attachment]"; filename=""',
      "Content-Type: application/octet-stream", "", "", "--Test--", ""]
    patch path, params: parts.join("\r\n"), headers: { "CONTENT_TYPE" => "multipart/form-data; boundary=Test" }
    assert_response :redirect
    assert message.reload.attachment?
    assert_equal "Multipart", message.plain_text_body

    patch path, params: { message: { attachment: "" } }
    assert_response :redirect
    assert_not message.reload.attachment?
    assert_equal "Multipart", message.plain_text_body
  end

  test "a blank editor caption falls back to the current filename" do
    host! "once.campfire.test"
    sign_in :david
    room = rooms(:watercooler)
    post room_messages_url(room, format: :turbo_stream),
      params: { message: { attachment: fixture_file_upload("moon.jpg", "image/jpeg"), body: "<div><br></div>" } }
    assert_response :success
    message = Message.last
    assert_equal "moon.jpg", message.plain_text_body
    delivered = []
    hook = webhooks(:bender)
    WebMock.stub_request(:post, hook.url).to_return do |request|
      delivered << JSON.parse(request.body).dig("message", "body", "plain")
      { status: 200, body: "" }
    end
    ["<div>&nbsp;</div>", "<p> Ready </p>", mention_attachment_for(:bender)].each do |caption|
      message.update!(body: caption)
      hook.deliver(message.reload)
    end
    assert_equal ["moon.jpg", "Ready", ""], delivered

    ["Caption", " ", "<div><br></div>"].each do |body|
      patch room_message_url(room, message), params: { message: { body: body } }
      assert_response :redirect
      assert_equal(body == "Caption" ? body : "moon.jpg", message.reload.plain_text_body)
    end
  end

  test "bots resolve the room message before decoding the boost" do
    path = room_bot_message_boosts_url(rooms(:watercooler), users(:bender).bot_key, messages(:first))
    assert_no_difference -> { Boost.count } do
      ["", " ", "café".encode("ISO-8859-1")].each do |body|
        post path, params: body, headers: { "Content-Type" => "text/plain" }
        assert_response :not_found
      end
    end
  end

  test "a bot can replace deeply nested content and the reply matches history" do
    room = rooms(:watercooler)
    key = users(:bender).bot_key
    post room_bot_messages_url(room, key), params: +"Original"
    assert_response :created
    message = Message.last
    message.rich_text_body.update_column(:body, "<div>" * 110 + "broken" + "</div>" * 110)
    message.boosts.create!(booster: users(:david), content: ":campfire:")
    patch room_bot_message_url(room, key, message), params: +"Repaired"
    assert_response :ok
    reply = JSON.parse(response.body)
    assert_equal "Repaired", reply.dig("body", "plain_text")
    get room_bot_messages_url(room, key)
    assert_response :ok
    assert_equal reply, JSON.parse(response.body).find { it["id"] == message.id }
    assert_equal 1, message.reload.boosts.count
  end

  test "a long blank text acknowledgement stays silent until a nonblank byte arrives" do
    blank = " " * (70 * 1024)
    webhook = webhooks(:bender)
    WebMock.stub_request(:post, webhook.url).to_return(
      { status: 200, body: blank, headers: { "Content-Type" => "text/plain" } },
      { status: 200, body: blank + "x", headers: { "Content-Type" => "text/html" } })
    assert_no_difference("Message.count") { webhook.deliver(messages(:first)) }
    assert_difference("Message.count", 1) { webhook.deliver(messages(:first)) }
    assert_equal "x", Message.last.plain_text_body.strip
  end

  test "webhook replies use the registered MIME symbol as the extension" do
    {
      "image/jpeg" => "jpeg", "text/markdown" => "md", "audio/mpeg" => "mp3",
      "video/mp4" => "mp4", "application/problem+json" => "json", "application/x-grail-test" => ""
    }.each do |kind, extension|
      WebMock.stub_request(:post, webhooks(:bender).url).
        to_return(status: 200, body: "1234", headers: { "Content-Type" => kind })
      assert_difference -> { Message.count }, 1 do
        webhooks(:bender).deliver(messages(:first))
      end
      assert_equal "attachment.#{extension}", Message.last.attachment.filename.to_s
      assert_equal "1234", Message.last.attachment.download
    end
  end

  test "Once checks the attachment limit on creation only" do
    room = rooms(:watercooler)
    key = users(:bender).bot_key
    post room_bot_messages_url(room, key), params: +"Deploying"
    assert_response :created
    message = Message.last

    with_max_attachment_size 10.kilobytes do
      patch room_bot_message_url(room, key, message),
        params: { attachment: fixture_file_upload("moon.jpg", "image/jpeg") }
    end
    assert_response :ok
    assert_operator message.reload.attachment.byte_size, :>, 10.kilobytes
    assert_equal "Deploying", message.plain_text_body
  end
end
