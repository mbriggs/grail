require "application_system_test_case"

class GrailSearchBrowserTest < ApplicationSystemTestCase
  test "long room labels keep the result heading on one line on either side" do
    sign_in "jz@37signals.com"
    room = rooms(:designers)
    room.update!(name: "Private " + "planning " * 14)
    [users(:jz), users(:david)].each do |author|
      room.messages.create!(creator: author, body: "Agendaexample")
    end
    visit searches_path(q: "Agendaexample")
    assert_selector "#search-results .message--formatted", count: 2
    [375, 639, 640, 1280].each do |width|
      page.driver.browser.execute_cdp "Emulation.setDeviceMetricsOverride", width: width, height: 844, deviceScaleFactor: 1, mobile: false
      assert_equal width < 640, page.has_css?(".searches__recents", wait: 0)
      assert_equal width >= 640, page.has_css?("#app-logo", wait: 0)
      page.driver.browser.save_screenshot("#{ENV['ONCE_CAPTURE']}heading-#{width}.png") if ENV["ONCE_CAPTURE"]
      all("#search-results .message").each do |message|
        author = message.find(".message__author")
        label = message.find(".message__room")
        assert_equal room.name.strip, label.find("a").text.strip
        assert_operator label.rect.height, :<, 30
        assert_equal message[:class].include?("message--me"), label.rect.x < author.rect.x
      end
    end
  ensure
    page.driver.browser.execute_cdp "Emulation.clearDeviceMetricsOverride"
  end
end
