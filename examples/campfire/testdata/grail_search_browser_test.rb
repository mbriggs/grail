require "application_system_test_case"

class GrailSearchBrowserTest < ApplicationSystemTestCase
  test "opening a recent query preserves order and submitting it again promotes it" do
    sign_in "jz@37signals.com"
    visit searches_path
    history = -> { all(".searches__recents a.room, .rooms a.room", visible: true).map(&:text) }
    12.times do |i|
      field = find("input[role=searchbox]")
      field.set("term-#{i + 1}")
      field.send_keys(:return)
      assert_field "q", with: "term #{i + 1}"
    end
    expected = 12.downto(3).map { |i| "“term #{i}”" }
    assert_equal expected, history.call
    click_link "“term 5”"
    assert_field "q", with: "term 5"
    assert_equal expected, history.call
    find("input[role=searchbox]").send_keys(:return)
    assert_selector ".room:first-child", text: "“term 5”"
    assert_equal expected.unshift(expected.delete("“term 5”")), history.call
  end

  test "tabbing through a full history reaches clear and restores the mobile search hint" do
    sign_in "jz@37signals.com"
    11.times { |i| users(:jz).searches.record("Planning meeting for project #{i}") }
    browser = page.driver.browser
    [1280, 375].each do |width|
      browser.execute_cdp "Emulation.setDeviceMetricsOverride", width: width, height: 720, deviceScaleFactor: 1, mobile: false
      visit searches_path(q: "pepper")
      list = width < 640 ? ".searches__recents" : ".rooms"
      links = all("#{list} a.room", count: 10)
      assert_equal 10.downto(1).map { |i| "“Planning meeting for project #{i}”" }, links.map(&:text)
      find("input[role=searchbox]").click
      assert_equal width >= 640, page.has_css?(".composer__input-hint", wait: 0)
      links.first.execute_script("this.focus()")
      10.times { browser.action.send_keys(:tab).perform }
      clear = find("#{list} button:focus")
      assert_operator clear.rect.x + clear.rect.width, :<=, width
      assert_selector ".composer__input-hint"
      browser.save_screenshot("#{ENV['ONCE_CAPTURE']}recent-#{width}.png") if ENV["ONCE_CAPTURE"]
    end
  ensure
    page.driver.browser.execute_cdp "Emulation.clearDeviceMetricsOverride"
  end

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
