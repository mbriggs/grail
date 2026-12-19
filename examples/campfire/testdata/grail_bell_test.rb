require "system/subscribing_to_notifications_test"

class SubscribingToNotificationsTest
  test "denied permission in a Chrome tab opens only browser instructions" do
    browser = page.driver.browser
    agent = page.evaluate_script("navigator.userAgent").sub("HeadlessChrome", "Chrome")
    browser.execute_cdp "Network.setUserAgentOverride", userAgent: agent
    @scripts << add_script('Object.defineProperty(Notification, "permission", { value: "denied" })')
    join_room rooms(:hq)
    click_on "Notification settings for this room"
    within "dialog[open]" do
      assert_selector "details", count: 1
      assert_selector "details[open] summary", text: "Check your Chrome settings"
      assert_text "Site Settings"
      assert_selector "img[alt='View site information']"
    end
  ensure
    browser.execute_cdp "Network.setUserAgentOverride", userAgent: ""
  end

  test "the first click is remembered separately in a standalone window" do
    join_room rooms(:hq)
    bell = 'button[data-notifications-target="bell"]'
    assert_selector "#{bell}.btn--pulsing img[src*='notification-bell-alert']"
    click_on "Notification settings for this room"
    assert_selector 'dialog[open]'
    assert_no_selector "#{bell}.btn--pulsing"
    visit room_path(rooms(:hq))
    assert_selector "#{bell} img[src*='notification-bell-alert']"
    assert_no_selector "#{bell}.btn--pulsing"
    @scripts << add_script(<<~JS)
      const originalMatchMedia = matchMedia.bind(window)
      window.matchMedia = name => name === "(display-mode: standalone)" ? {matches:true} : originalMatchMedia(name)
    JS
    visit room_path(rooms(:hq))
    assert_selector "#{bell}.btn--pulsing img[src*='notification-bell-alert']"
    click_on "Notification settings for this room"
    assert_selector 'dialog[open]'
    visit room_path(rooms(:hq))
    assert_selector "#{bell} img[src*='notification-bell-alert']"
    assert_no_selector "#{bell}.btn--pulsing"
  end
end
