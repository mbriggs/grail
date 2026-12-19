require "application_system_test_case"

class GrailComposerTest < ApplicationSystemTestCase
  test "a delayed cancel can miss a newer presentation" do
    sign_in "jz@37signals.com"
    room = rooms(:designers)
    message = room.messages.create!(creator: users(:jz), body: "First version")
    join_room room
    within_message message do
      reveal_message_actions
      find(".message__edit-btn").click
      assert_selector "lexxy-editor", text: "First version"
      execute_script <<~JS, room_message_path(room, message), dom_id(message, :presentation)
        const [path, target] = arguments
        const original = window.fetch
        window.fetch = async (url, options) => {
          const response = await original(url, options)
          if (new URL(response.url).pathname === path && options.method.toUpperCase() === "GET") {
            window.fetch = original
            document.body.dataset.cancelHeld = "true"
            await new Promise(resolve => window.resumeCancel = resolve)
          }
          return response
        }
        document.addEventListener("turbo:before-stream-render", event => {
          if (event.detail.newStream.target === target) document.body.dataset.editDelivered = "true"
        })
      JS
      find(".message__edit-close-btn").click
    end
    assert_selector "body[data-cancel-held]"
    message.update!(body: "Latest version")
    message.broadcast_replace_to room, :messages, target: [ message, :presentation ], partial: "messages/presentation", attributes: { maintain_scroll: true }
    assert_selector "body[data-edit-delivered]"
    execute_script "window.resumeCancel()"
    assert_selector "##{dom_id(message, :presentation)}", text: "First version"
    visit room_path(room)
    assert_selector "##{dom_id(message, :presentation)}", text: "Latest version"
  end

  test "Backspace removes one selected mention and undo restores both" do
    sign_in "jz@37signals.com"
    room = rooms(:designers)
    mention = mention_attachment_for(:jason)
    message = room.messages.create!(creator: users(:jz), body: "<p>Hello #{mention} and #{mention}!</p>")
    join_room room
    within_message message do
      reveal_message_actions
      find(".message__edit-btn").click
      all("lexxy-editor .mention", count: 2).last.click
      assert_selector ".node--selected .mention", count: 1
      page.send_keys :backspace
      assert_selector "lexxy-editor .mention", count: 1
      page.send_keys [ RUBY_PLATFORM.include?("darwin") ? :command : :control, "z" ]
      assert_selector "lexxy-editor .mention", count: 2
      click_on "Save changes"
      assert_no_selector "lexxy-editor"
      assert_selector ".mention", count: 2
    end
    assert_equal [users(:jason)], message.reload.mentionees
  end

  test "formatted text survives live delivery and history after an edit" do
    sign_in "jz@37signals.com"
    room = rooms(:designers)
    join_room room
    client_id = 'Guide "A & B" <draft>'
    path = room_messages_path(room)
    %w[First Revised].each do |version|
      body = "<strong>#{version} A &amp; B</strong> <em>&lt;section&gt;</em>"
      method = version == "First" ? "POST" : "PATCH"
      execute_script <<~JS, path, method, client_id, body
        const [path, method, id, body] = arguments
        const headers = {Accept: method === "POST" ? "text/vnd.turbo-stream.html" : "text/html"}
        const token = document.querySelector('meta[name="csrf-token"]')
        if (token) headers["X-CSRF-Token"] = token.content
        fetch(path, {method, headers, body:new URLSearchParams({"message[body]":body,"message[client_message_id]":id})})
      JS
      assert_selector ".message strong", text: "#{version} A & B"
      message = room.messages.find_by!(client_message_id: client_id)
      path = room_message_path(room, message)
      [nil, path, room_path(room)].each do |destination|
        visit destination if destination
        # The standalone Rails response supplies a hidden edit frame.
        visibility = destination == path ? :hidden : :visible
        within "##{dom_id(message)}", visible: visibility do
          assert_selector "strong", text: "#{version} A & B", visible: visibility
          assert_selector "em", text: "<section>", visible: visibility
          assert_equal client_id, current_scope["data-client-message-id"]
        end
      end
      wait_for_cable_connection
    end
  end

  test "text arrives while the first of two uploads is held" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    type_in_composer "Notes for the team"
    hold_first_upload
    click_on "send"
    assert_selector ".message:not([data-pending-message]) .message__body", text: "Notes for the team"
    assert_equal ["black_hole.jpg"], evaluate_script("uploads")
    execute_script "releaseUpload()"
    assert_no_selector "[data-pending-message] .message__pending-upload"
    assert_equal %w[black_hole.jpg moon.jpg], evaluate_script("uploads")
  end

  test "switching rooms keeps both uploads in the original room" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    hold_first_upload
    before = Message.maximum(:id)
    click_on "send"
    assert_selector "[data-pending-message] .message__pending-upload"
    find("a.btn", text: "HQ", exact_text: true).click
    assert_selector "form[action='#{room_messages_path(rooms(:hq))}']"
    execute_script "releaseUpload()"
    page.document.synchronize do
      raise Capybara::ExpectationNotMet, "Uploads: #{evaluate_script('uploads')}" unless Message.where("id > ?", before).count == 2
    end
    assert_equal [rooms(:designers).id] * 2, Message.where("id > ?", before).pluck(:room_id)
    # The disconnected composer finds the new room's messages outlet.
    assert_selector "[data-pending-message] .message__pending-upload", text: "moon.jpg"
  end

  def hold_first_upload
    find("input[type=file][data-action~='composer#filePicked']", visible: :all).set(
      %w[moon.jpg black_hole.jpg].map { |name| file_fixture(name).to_s })
    assert_selector ".composer__file", count: 2
    execute_script <<~JS
      const send = XMLHttpRequest.prototype.send
      window.uploads = []
      XMLHttpRequest.prototype.send = function(body) {
        const file = body instanceof FormData && body.get("message[attachment]")
        if (file && uploads.push(file.name) === 1) {
          window.releaseUpload = () => send.call(this, body)
        } else {
          send.call(this, body)
        }
      }
    JS
  end

  test "opening an edit near a screen edge brings the whole editor into view" do
    sign_in "jz@37signals.com"
    room = rooms(:designers)
    posts = 24.times.map { |i| room.messages.create!(creator: users(:jz), body: "Post #{i}") }
    [[1280, 720, "start"], [390, 430, "end"]].each do |width, height, edge|
      page.driver.browser.execute_cdp "Emulation.setDeviceMetricsOverride", width: width, height: height, deviceScaleFactor: 1, mobile: false
      join_room room
      within_message posts[12] do
        execute_script("arguments[0].scrollIntoView({block: arguments[1]})", find(".message__body"), edge)
        reveal_message_actions
        find(".message__edit-btn").click
        assert_edit_editor_text "Post 12"
        assert_selector ".message__body-content--editing" do |editor|
          evaluate_script("Math.abs(arguments[0].getBoundingClientRect().y + arguments[0].offsetHeight / 2 - innerHeight / 2)", editor) < 40
        end
        page.driver.browser.save_screenshot("#{ENV['ONCE_CAPTURE']}center-#{width}.png") if ENV["ONCE_CAPTURE"]
      end
    end
  ensure
    page.driver.browser.execute_cdp "Emulation.clearDeviceMetricsOverride"
  end

  test "shortcuts on delete still target the text edit" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    within_message messages(:third) do
      [:escape, [:control, :enter]].each do |keys|
        reveal_message_actions
        find(".message__edit-btn").click
        fill_in_rich_text_area "message_body", with: "Changed by shortcut"
        find_button("Delete message").send_keys(keys)
        assert_no_button "Save changes"
        assert_text(keys == :escape ? "Third time's a charm." : "Changed by shortcut")
      end
    end
  end

  test "escape on the save button discards a message edit" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    within_message messages(:third) do
      reveal_message_actions
      find(".message__edit-btn").click
      fill_in_rich_text_area "message_body", with: "Discard this"
      [[375, 720, "dark"], [640, 720, "light"], [1280, 844, "light"]].each do |width, height, scheme|
        page.driver.browser.execute_cdp "Emulation.setDeviceMetricsOverride", width: width, height: height, deviceScaleFactor: 1, mobile: false
        page.driver.browser.execute_cdp "Emulation.setEmulatedMedia", features: [{ name: "prefers-color-scheme", value: scheme }]
        save = find_button("Save changes")
        delete = find_button("Delete message")
        close = find_link("Close editor and discard changes")
        assert_operator save.rect.x + save.rect.width, :<, delete.rect.x
        assert_operator delete.rect.x - (close.rect.x + close.rect.width), :>=, close.rect.width
        page.driver.browser.save_screenshot("#{ENV['ONCE_CAPTURE']}edit-#{width}.png") if ENV["ONCE_CAPTURE"]
      end
      execute_script("arguments[0].focus()", find_button("Save changes"))
      page.send_keys :escape
      assert_no_button "Save changes"
      assert_text "Third time's a charm."
    end
  ensure
    page.driver.browser.execute_cdp "Emulation.clearDeviceMetricsOverride"
    page.driver.browser.execute_cdp "Emulation.setEmulatedMedia", features: []
  end

  test "a failed send keeps the formatting of the submitted message" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    type_in_composer "Lost ~~reply~~ here"
    page.driver.browser.network_conditions = { offline: true, latency: 0, throughput: 0 }
    click_on "send"
    assert_selector ".message--failed .lexxy-content s", text: "reply"
  ensure
    page.driver.browser.delete_network_conditions
  end

  test "plain up edits my last message even after the composer loses focus" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    page.execute_script("document.activeElement.blur()")
    page.send_keys [:shift, :up]
    assert_no_selector ".message__body-content--editing"
    page.send_keys :up
    assert_edit_editor_text "Third time's a charm."
  end

  test "focus gives a narrow composer more room and the desktop toolbar opens below the draft" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    page.driver.browser.execute_cdp "Emulation.setDeviceMetricsOverride", width: 390, height: 844, deviceScaleFactor: 1, mobile: false
    page.execute_script("document.activeElement.blur()")
    assert_selector ".composer__context-btn"
    assert_selector ".composer__input-hint"
    assert_no_selector ".composer__rich-text-btn"
    width = composer_editor.rect.width
    type_in_composer "Still writing this"
    assert_no_selector ".composer__context-btn"
    assert_no_selector ".composer__input-hint"
    assert_operator composer_editor.rect.width, :>, width
    assert_selector ".composer__attachment-btn"
    assert_selector ".composer__record-btn"

    page.driver.browser.execute_cdp "Emulation.clearDeviceMetricsOverride"
    assert_selector ".composer__context-btn"
    find(".composer__rich-text-btn").click
    assert_selector "#composer lexxy-toolbar" do |toolbar|
      toolbar.find("button", match: :first).rect.y > composer_editor.rect.y
    end
    page.driver.browser.execute_cdp "Emulation.setDeviceMetricsOverride", width: 640, height: 720, deviceScaleFactor: 1, mobile: false
    within "#composer lexxy-toolbar" do
      find('[title="More options"]').send_keys(:enter)
      assert_selector 'button[name="ordered-list"]'
      page.driver.browser.save_screenshot("#{ENV['ONCE_CAPTURE']}toolbar-640.png") if ENV["ONCE_CAPTURE"]
    end
    assert_composer_text "Still writing this"
  ensure
    page.driver.browser.execute_cdp "Emulation.clearDeviceMetricsOverride"
  end

  test "typing before the boost form arrives" do
    load_boost_while_typing do
      page.driver.browser.action.send_keys(":wri").perform
      assert_equal ":wri", evaluate_script("document.activeElement.value")
    end
    within_message(messages(:third)) { assert_field "boost[content]", with: "" }
  end

  test "choosing a character after the boost form arrives" do
    load_boost_while_typing do
      page.driver.browser.execute_cdp("Input.imeSetComposition", text: "に", selectionStart: 1, selectionEnd: 1)
      assert_equal "に", evaluate_script("document.activeElement.value")
    end
    page.driver.browser.execute_cdp("Input.insertText", text: "日")
    within_message(messages(:third)) { assert_field "boost[content]", with: "日" }
  end

  def load_boost_while_typing
    page.driver.browser.execute_cdp("Emulation.setTouchEmulationEnabled", enabled: true, maxTouchPoints: 1)
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    within_message messages(:third) do
      reveal_message_actions
      execute_script <<~JS
        const get = window.fetch
        window.fetch = async (...args) => {
          if (String(args[0]).includes("/boosts/new")) {
            window.fetch = get
            await new Promise(resolve => window.deliverBoost = resolve)
          }
          return get(...args)
        }
      JS
      click_on "New boost"
      assert_selector "input.input--invisible:focus", visible: :all
      yield
      execute_script "window.deliverBoost()"
      assert_selector "input[name='boost[content]']:focus"
    end
  ensure
    page.driver.browser.execute_cdp("Emulation.setTouchEmulationEnabled", enabled: false)
  end
end
