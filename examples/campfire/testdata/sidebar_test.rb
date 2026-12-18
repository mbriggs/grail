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
    assert_select ".directs a.direct[href=?]", new_rooms_direct_path, count: 1
    assert_select ".directs #direct_rooms a.direct", count: 1
    assert_select ".directs button.direct", count: 16
    assert_select "button.direct", text: /Jason|Kevin/, count: 0
  end

  test "one creation entry and settings for the current room type" do
    sign_in :david
    get user_sidebar_url
    assert_select "a[href=?]", new_rooms_open_path, count: 1
    assert_select "a[href=?]", new_rooms_closed_path, count: 0
    assert_select "a[href$='/edit'][href^='/rooms/']", count: 0

    %i[opens closeds directs].each do |kind|
      room = users(:david).rooms.public_send(kind).first!
      get room_url(room)
      assert_select "a[href=?]", edit_polymorphic_path(room), count: 1
    end

    accounts(:signal).settings.restrict_room_creation_to_administrators = true
    accounts(:signal).save!
    sign_in :jz
    get user_sidebar_url
    assert_select "a[href=?]", new_rooms_open_path, count: 0
    assert_select "a[href=?]", new_rooms_direct_path, count: 1
  end

  test "ping labels and group portraits" do
    user = User.create!(name: "Viewer One", email_address: "viewer@demo.test", password: "secret123456")
    sign_in user
    people = ["Mary Ann Lee X", "Давид", "John", "Jill", "Bobby", "ǆuro ßeta"].map.with_index do |name, i|
      User.create!(name: name, email_address: "member#{i}@demo.test", password: "secret123456")
    end
    { 0 => "Viewer", 1 => "Mary", 2 => "MAL+Д", 5 => "MAL, Д, J, J, and B", 6 => "MAL, Д, J, J, B, and ǅSs" }.each do |count, label|
      post rooms_directs_url, params: { user_ids: people.first(count).map(&:id) }
      assert_response :redirect
      room = user.rooms.directs.order(id: :desc).first!
      get user_sidebar_url
      assert_select "a.direct[href=?]", room_path(room), count: 1 do |links|
        assert_equal "Ping with #{label}", links.first.text.squish
        assert_equal count.clamp(1, 4), links.first.css("img").size
      end
    end
  end

  test "a new sidebar read reflects another participant's profile" do
    user = User.create!(name: "Viewer", email_address: "viewer@demo.test", password: "secret123456")
    sign_in user
    person = users(:jason)
    post rooms_directs_url, params: { user_ids: [person.id] }
    get user_sidebar_url
    assert_select "#direct_rooms a.direct", text: /Jason/
    person.update!(name: "Newname Jones")
    get user_sidebar_url
    assert_select "#direct_rooms a.direct", text: /Newname/
  end
end
