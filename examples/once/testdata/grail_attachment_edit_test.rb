require "test_helper"

class GrailAttachmentEditTest < ActionDispatch::IntegrationTest
  test "edit the file and caption independently" do
    host! "once.campfire.test"
    sign_in :david
    room = rooms(:watercooler)
    message = room.messages.create!(creator: users(:david), body: "Keep me")
    path = room_message_url(room, message)

    patch path, params: { message: { attachment: fixture_file_upload("moon.jpg", "image/jpeg") } }
    assert_redirected_to path
    assert_equal "moon.jpg", message.reload.attachment.filename.to_s
    assert_equal "Keep me", message.plain_text_body

    patch path, params: { message: { attachment: fixture_file_upload("tone.mp3", "audio/mpeg"), body: "Changed" } }
    assert_redirected_to path
    assert_equal "tone.mp3", message.reload.attachment.filename.to_s
    assert_equal "Changed", message.plain_text_body

    patch path, params: { message: { attachment: fixture_file_upload("moon.jpg", "image/jpeg"), body: "" } }
    assert_redirected_to path
    assert_equal "moon.jpg", message.reload.plain_text_body

    patch path, params: { message: { body: "New text" } }
    assert_redirected_to path
    patch path, params: { message: { body: "" } }
    assert_redirected_to path
    assert_equal "moon.jpg", message.reload.plain_text_body
  end
end
