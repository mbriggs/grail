require "system/playing_audio_messages_test"

class PlayingAudioMessagesTest
  test "seek bar stays put on a narrow screen" do
    page.driver.browser.execute_cdp "Emulation.setDeviceMetricsOverride", width: 390, height: 844, deviceScaleFactor: 1, mobile: false
    room = rooms(:designers)
    message = room.messages.create_with_attachment! creator: users(:jason), client_message_id: "tone",
      attachment: Rack::Test::UploadedFile.new(file_fixture("tone.mp3"), "audio/mpeg")
    join_room room
    within "##{dom_id(message)} .audio-player" do
      assert_text "tone.mp3"
      assert_text "0:02"
      seek = find("input[type=range]")
      bounds = -> { seek.evaluate_script("this.getBoundingClientRect().toJSON()") }
      paused = bounds.call
      assert_operator paused.fetch("width"), :>=, 300
      page.driver.browser.save_screenshot("#{ENV['ONCE_CAPTURE']}player.png") if ENV["ONCE_CAPTURE"]
      click_on "Play tone.mp3"
      assert_button "Pause tone.mp3"
      assert_equal paused, bounds.call
    end
  ensure
    page.driver.browser.execute_cdp "Emulation.clearDeviceMetricsOverride"
  end
end
