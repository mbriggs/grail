require "test_helper"

class GrailModerationTest < ActionDispatch::IntegrationTest
  test "member access is denied before target lookup and form validation" do
    sign_in :kevin

    post user_ban_url("missing")
    assert_response :forbidden
    delete user_ban_url("missing")
    assert_response :forbidden
    delete account_user_url("missing")
    assert_response :forbidden
    patch account_user_url(users(:david))
    assert_response :forbidden
    patch account_url
    assert_response :forbidden
  end
end
