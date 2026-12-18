require "application_system_test_case"

class GrailUploadTest < ApplicationSystemTestCase
  test "only the message area and composer take files for the current room" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    type_in_composer "Unsent"
    execute_script <<~JS
      function transfer(selector, type, name) {
        const files = new DataTransfer()
        if (type === "paste") files.setData("text/plain", "Clipboard fallback")
        files.items.add(new File(["attachment"], name))
        const options = { bubbles: true, cancelable: true }
        const event = type === "paste"
          ? new ClipboardEvent(type, { ...options, clipboardData: files })
          : new DragEvent(type, { ...options, dataTransfer: files })
        document.querySelector(selector).dispatchEvent(event)
      }
      transfer(".composer__context-btn", "drop", "outside.txt")
      transfer("#message-area", "drop", "history<b>.txt")
      transfer("#composer button", "paste", "paste.txt")
    JS
    assert_equal %w[history<b>.txt paste.txt], all(".composer__file-caption").map { it.text.delete(" \n") }
    assert_equal "Unsent", composer_editor.text
  end

  test "adding a file leaves an open draft alone but deleting the post removes the editor" do
    room = rooms(:designers)
    message = room.messages.create!(creator: users(:jz), body: "Original")
    sign_in "jz@37signals.com"
    join_room room
    within_message message do
      reveal_message_actions
      find(".message__edit-btn").click
      fill_in_rich_text_area "message_body", with: "Local draft"
    end

    page.execute_script(<<~JS)
      document.addEventListener("turbo:before-stream-render", event => {
        if (event.target.target === "#{dom_id(message, :presentation)}") {
          const render = event.detail.render
          event.detail.render = async stream => {
            await render(stream)
            document.body.dataset.replaced = "true"
          }
        }
      })
    JS
    message.update!(attachment: { io: StringIO.new("draft"), filename: "draft.txt", content_type: "text/plain" })
    message.broadcast_replace_to room, :messages, target: [message, :presentation], partial: "messages/presentation", attributes: { maintain_scroll: true }
    assert_selector "body[data-replaced]"
    within_message message do
      assert_selector "lexxy-editor", text: "Local draft"
      find(".message__edit-close-btn").click
      assert_text "draft.txt"
      reveal_message_actions
      find(".message__edit-btn").click
      assert_selector ".message__body-content--editing", text: "draft.txt"
    end
    message.destroy!
    message.broadcast_remove
    assert_no_selector "##{dom_id(message)}", visible: :all
  end

  test "selected images preview locally in filename order and can be removed individually" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    input = find("input[type=file][data-action~='composer#filePicked']", visible: :all)
    input.set(%w[moon.jpg black_hole.jpg].map { file_fixture(it).to_s })
    assert_selector ".composer__file img[src^='blob:']", count: 2
    assert_equal %w[black_hole.jpg moon.jpg], all(".composer__file-caption").map { it.text.delete(" \n") }
    find(".composer__file", text: "black_hole").click
    assert_selector ".composer__file", count: 1
    assert_selector ".composer__file", text: "moon"
  end

  test "long filenames keep their extension visible" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    Dir.mktmpdir do |dir|
      files = %w[csv pdf].map do |ext|
        path = File.join(dir, "Quarterly report for international accounts.final.#{ext}")
        File.write(path, "draft")
        path
      end
      find("input[type=file][data-action~='composer#filePicked']", visible: :all).set(files)
    end
    assert_selector ".composer__file-caption", count: 2
    all(".composer__file-caption").zip(%w[csv pdf]).each do |caption, ext|
      assert_equal ext, caption.find("span:last-child").text
      assert caption.evaluate_script("this.firstElementChild.scrollWidth > this.firstElementChild.clientWidth")
      assert caption.evaluate_script("this.lastElementChild.getBoundingClientRect().right <= this.getBoundingClientRect().right + 1")
    end
  end
end
