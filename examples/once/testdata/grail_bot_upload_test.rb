require "test_helper"

class GrailBotUploadTest < ActionDispatch::IntegrationTest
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
