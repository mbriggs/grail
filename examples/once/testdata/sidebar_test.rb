require "test_helper"
class GrailSidebarTest < ActionDispatch::IntegrationTest
  test "initial suggestions and first group ping" do
    user = User.create!(name: "Viewer", email_address: "viewer@demo.test", password: "secret123456")
    sign_in user
    24.times { |i| User.create!(name: "Visitor #{i}", email_address: "v#{i}@demo.test", password: "secret123456") }
    get user_sidebar_url
    assert_select "button.direct", count: 19
    assert_select "button.direct", text: /Bender/
    assert_select "button.direct", text: /Viewer/, count: 0
    post rooms_directs_url, params: { user_ids: [users(:jason).id, users(:kevin).id] }
    assert_response :redirect
    get user_sidebar_url
    assert_select "button.direct", count: 16
    assert_select "button.direct", text: /Jason|Kevin/, count: 0
  end
end
