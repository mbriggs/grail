require "test_helper"

class GrailSoundTest < ActionDispatch::IntegrationTest
  test "match whole commands in plain text and present known sounds" do
    host! "once.campfire.test"
    sign_in :david
    room = rooms(:watercooler)
    message = room.messages.create!(creator: users(:david), body: "<p>/play <strong>bell</strong></p>")
    assert_equal "sound", message.content_type
    get room_message_url(room, message)
    assert_response :success
    assert_select ".sound button", text: "🔊"
    assert_select ".sound", text: /🔔/
    message.update!(body: "/play deeper")
    get room_message_url(room, message)
    assert_select ".sound img[width='188'][height='80']"
    message.attachment.attach(io: File.open(file_fixture("moon.jpg")), filename: "moon.jpg")
    assert_equal "attachment", message.content_type
    ["<p> /play bell</p>", "<p>/play bell </p>", "/play Bell", "/play missing", "/play  bell", "/play bell!", "/play bell<br>later"].each do |input|
      assert_equal "text", Message.new(body: input).content_type, input
    end
    assert_equal "sound", Message.new(body: " /play bell ").content_type
    assert_equal 56, Sound.names.size
    Sound.names.each do |name|
      assert_equal name, Message.new(body: "/play #{name}").sound.name
    end
  end
end
