require "test_helper"

class GrailMemberProfileTest < ActionDispatch::IntegrationTest
  [:david, :jz].each do |viewer|
    test "#{viewer} can follow a retained message to a departed author" do
      sign_in viewer
      author = users(:kevin)
      author.deactivate
      get user_url(author)
      assert_response :ok
      assert_select "section.panel h1", author.name
      assert_select "section.panel img[alt='Profile avatar']"
      assert_includes response.body, "#{author.name} is no longer on this account"
      assert_not_includes response.body, author.bio
      assert_select "section.panel form, fieldset, a[href^='mailto:']", count: 0
      assert_not User.visible_to(users(viewer)).exists?(author.id)
    end

    test "#{viewer} sees a ban without a ping or transfer link" do
      sign_in viewer
      author = users(:kevin)
      author.ban
      get user_url(author)
      assert_response :ok
      assert_select "section.panel .banned h1", author.name
      assert_select "section.panel fieldset, form[action*='/rooms/directs']", count: 0
      admin = users(viewer).administrator?
      assert_select "section.panel form[action*='/ban']", count: admin ? 1 : 0
      assert_select "a[href^='mailto:']", count: admin ? 1 : 0
      assert_equal admin, User.visible_to(users(viewer)).exists?(author.id)
    end
  end
end
