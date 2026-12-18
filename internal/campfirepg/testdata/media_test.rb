require "test_helper"

class GrailMediaTest < ActionDispatch::IntegrationTest
  test "formatted text and the attachment lifecycle" do
    sign_in :david
    room = rooms(:pets)
    post room_messages_url(room, format: :turbo_stream), params: {
      message: {body: "<p>Fish &amp; <strong>chips</strong></p>", attachment: fixture_file_upload("moon.jpg", "image/jpeg")}
    }
    assert_response :success
    message = room.messages.last
    result = {text: message.plain_text_body, filename: message.attachment.filename.to_s,
      preview: message.attachment.variant(:thumb).processed?, bold: message.body.to_s.include?("<strong>chips</strong>")}
    patch room_message_url(room, message), params: {message: {body: ""}}
    assert_redirected_to room_message_url(room, message)
    result[:fallback] = message.reload.plain_text_body
    result[:indexed] = room.messages.search("moon").exists?(message.id)
    delete room_message_url(room, message)
    result[:removed] = !Message.exists?(message.id)
    File.write(ENV.fetch("GRAIL_MEDIA_TRACE"), JSON.pretty_generate(result) + "\n")
  end
end
