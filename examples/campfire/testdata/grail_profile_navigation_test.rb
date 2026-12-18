require "application_system_test_case"

class GrailProfileNavigationTest < ApplicationSystemTestCase
  test "keyboard users can bypass settings and recent search navigation" do
    sign_in users(:david).email_address
    users(:david).searches.record("Recent")
    rooms(:designers).messages.create!(body: "Uniqueagenda", creator: users(:david))
    [edit_account_path, searches_path(q: "Uniqueagenda")].each do |path|
      visit path
      find_link("Skip to main content", visible: :all).execute_script("this.focus()")
      assert_selector ".skip-navigation:focus"
      page.driver.browser.action.send_keys(:return).perform
      Selenium::WebDriver::Wait.new(timeout: 5).until { page.current_url.end_with?("#main-content") }
      page.driver.browser.action.send_keys(:tab).perform
      assert_selector "#main-content :focus"
    end
  end

  test "the author link returns to the original search query" do
    sign_in users(:jz).email_address
    rooms(:designers).messages.create!(body: "Salt and pepper", creator: users(:david), client_message_id: "search")
    query = 'salt ?&+#"</AND>'
    visit searches_path(q: query)
    find(".message__avatar a").click
    assert_current_path user_path(users(:david))
    click_on "Go Back"
    assert_field "q", with: query
    assert_selector ".message__body", text: "Salt and pepper"
  end

  [:david, :jz].each do |viewer|
    test "#{viewer} can go back from settings to their public profile" do
      user = users(viewer)
      sign_in user.email_address
      visit user_path(user)
      click_on "Edit my profile"
      assert_current_path user_profile_path
      click_on "Go Back"
      assert_current_path user_path(user)
    end
  end
end
