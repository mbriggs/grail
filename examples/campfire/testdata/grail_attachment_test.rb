require "application_system_test_case"

class GrailAttachmentTest < ApplicationSystemTestCase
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
    browser.execute_cdp "Emulation.clearDeviceMetricsOverride"
  end
end
