require "application_system_test_case"

class GrailProfileNavigationTest < ApplicationSystemTestCase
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
