require "test_helper"

class GrailAttachmentEditTest < ActionDispatch::IntegrationTest
  test "clearing a caption switches search to the filename until deletion" do
    sign_in :david
    room = rooms(:watercooler)
    message = room.messages.create_with_attachment!(creator: users(:david),
      body: "<p>Fish &amp; <strong>chips</strong></p>", attachment: fixture_file_upload("moon.jpg", "image/jpeg"))
    path = room_message_url(room, message)
    get path
    assert_select "#presentation_message_#{message.id}" do
      assert_select "img.message__attachment"
      assert_select "strong", text: "chips", count: 0
    end
    assert_equal "Fish & chips", message.plain_text_body
    scope = room.messages.where(id: message.id)
    assert_equal [message], scope.search("chips")
    assert_empty scope.search("moon")
    patch path, params: { message: { body: "" } }
    assert_redirected_to path
    assert_equal "moon.jpg", message.reload.plain_text_body
    assert_empty scope.search("chips")
    assert_equal [message], scope.search("moon")
    delete path, as: :turbo_stream
    assert_response :success
    assert_empty scope.search("moon")
    assert_empty ActiveStorage::Attachment.where(record: message)
  end

  test "only a standalone file has a preview and only text offers Reply" do
    host! "once.campfire.test"
    sign_in :david
    room = rooms(:watercooler)
    file = room.messages.create_with_attachment!(creator: users(:david),
      attachment: fixture_file_upload("moon.jpg", "image/jpeg"))
    blob = file.attachment.blob
    blob.variant(resize_to_limit: [1024, 768]).processed
    body = %(<blockquote><action-text-attachment sgid="#{blob.attachable_sgid}"></action-text-attachment></blockquote>)
    quote = room.messages.create!(creator: users(:david), body: body)

    get room_url(room)
    assert_response :success
    assert_select "#message_#{file.id}" do
      assert_select "img.message__attachment"
      assert_select "a[title=Download]"
      assert_select "button[title=Share]"
      assert_select "[title=Reply]", count: 0
    end
    assert_select "#message_#{quote.id} blockquote" do
      assert_select ".attachment__name", text: "moon.jpg"
      assert_select ".attachment__size", text: "12.5 KB"
      assert_select "img", count: 0
    end
    menu = css_select("script[data-messages-target=actionsMenuTemplate]").first
    assert_select Nokogiri::HTML5.fragment(menu.text), "button[title=Reply]"
  end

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
    get path
    assert_response :success
    assert_select "#presentation_message_#{message.id}" do |elements|
      assert_includes elements.first.text, "moon.jpg"
      refute_includes elements.first.text, "Keep me"
    end

    assert_changes -> { message.reload.attachment.blob.id } do
      patch path, params: { message: { attachment: fixture_file_upload("moon.jpg", "image/jpeg") } }
      assert_redirected_to path
    end

    patch path, params: { message: { attachment: fixture_file_upload("tone.mp3", "audio/mpeg"), body: "Changed" } }
    assert_redirected_to path
    assert_equal "tone.mp3", message.reload.attachment.filename.to_s
    assert_equal "Changed", message.plain_text_body

    get edit_room_message_url(room, message)
    assert_response :success
    assert_select "turbo-frame" do
      assert_select "audio", count: 1
      assert_select "lexxy-editor, textarea", count: 0
      assert_select "button", text: /Delete message/
      assert_select "a", text: /Close editor/
    end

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
