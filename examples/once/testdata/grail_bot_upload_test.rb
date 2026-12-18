require "test_helper"

class GrailBotUploadTest < ActionDispatch::IntegrationTest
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
