require "application_system_test_case"

class GrailAttachmentTest < ApplicationSystemTestCase
  test "detaching a file changes the available message actions" do
    sign_in "jz@37signals.com"
    room = rooms(:designers)
    message = room.messages.create_with_attachment! creator: users(:jz), client_message_id: "detach",
      body: "Original", attachment: { io: file_fixture("moon.jpg").open, filename: "moon.jpg", content_type: "image/jpeg" }
    join_room room
    within_message message do
      reveal_message_actions
      assert_selector "[aria-label='Download']"
      assert_no_selector "[aria-label='Reply']"
      execute_script <<~JS, room_message_path(room, message)
        const headers = {}
        const token = document.querySelector('meta[name="csrf-token"]')
        if (token) headers["X-CSRF-Token"] = token.content
        fetch(arguments[0], {method:"PATCH", headers, body:new URLSearchParams({"message[attachment]":""})})
      JS
      assert_selector "[data-reply-target='body']", text: "Original"
      # The broadcast replaces the presentation alone, leaving the old menu.
      assert_selector "[aria-label='Download']", visible: :all
    end
    join_room room
    within_message message do
      reveal_message_actions
      assert_selector "[aria-label='Reply']"
      assert_no_selector "[aria-label='Download']", visible: :all
    end
  end

  # Use the same upload and viewports as web/testdata/files.mjs.
  test "room thumbnail and full size viewer" do
    browser = page.driver.browser
    sign_in "jz@37signals.com"
    room = rooms(:designers)
    message = Rails.root.join("app/assets/images/campfire-icon.png").open("rb") do |icon|
      room.messages.create_with_attachment! creator: users(:jz), client_message_id: "picture",
        attachment: { io: icon, filename: "picture.png", content_type: "image/png" }
    end

    [1280, 390].each do |width|
      browser.execute_cdp "Emulation.setDeviceMetricsOverride", width: width, height: 844, deviceScaleFactor: 1, mobile: false
      browser.execute_cdp "Emulation.setEmulatedMedia", features: [{ name: "prefers-color-scheme", value: width == 390 ? "dark" : "light" }]
      join_room room
      preview = find("##{dom_id(message)} img.message__attachment")
      assert_equal [142, 156], evaluate_script("[arguments[0].offsetWidth, arguments[0].offsetHeight]", preview)
      browser.save_screenshot("#{ENV['ONCE_CAPTURE']}attachment-#{width}.png") if ENV["ONCE_CAPTURE"]
      preview.click
      assert_selector "dialog[open] .lightbox__image" do |image|
        evaluate_script("[arguments[0].naturalWidth, arguments[0].naturalHeight]", image) == [284, 312]
      end
      within "dialog[open]" do
        [find_button("Close image viewer"), find_link("Download file")].each do |control|
          w, h = evaluate_script("[arguments[0].offsetWidth, arguments[0].offsetHeight]", control)
          assert_includes 40..48, w
          assert_equal w, h
        end
      end
      browser.save_screenshot("#{ENV['ONCE_CAPTURE']}viewer-#{width}.png") if ENV["ONCE_CAPTURE"]
      page.send_keys :escape
      assert_no_selector "dialog[open]"
    end
  ensure
    browser.execute_cdp "Emulation.setEmulatedMedia", features: []
    browser.execute_cdp "Emulation.clearDeviceMetricsOverride"
  end
end
