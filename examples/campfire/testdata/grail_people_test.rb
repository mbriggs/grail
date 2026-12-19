require "application_system_test_case"

class GrailPeopleTest < ApplicationSystemTestCase
  test "shared rooms follow the browser locale after a sidebar reload" do
    sign_in "jz@37signals.com"
    rooms(:designers).update!(name: "Édition club")
    join_room rooms(:hq)
    assert_selector '#shared_rooms a[data-sorted-list-name="Édition club"] ~ a[data-sorted-list-name="HQ"]'
  end

  test "closed room edit separates members and keeps selections while filtering" do
    18.times do |i|
      User.create!(name: "Person #{i}", email_address: "person#{i}@example.com", password: "secret123456")
    end
    guest = User.create!(name: "Renée O'Neil", email_address: "renee@example.com", password: "secret123456")
    sign_in "david@37signals.com"
    visit edit_rooms_closed_path(rooms(:designers))
    within "[data-filter-target=list]" do
      assert_selector "li + hr.full-width + li", count: 1
      assert_no_selector "li:has(input:not(:checked)) ~ li:has(input:checked)"
    end
    fill_in "search", with: "RENÉE"
    assert_selector "[data-filter-target=list] li", count: 1, text: guest.name
    find("li", text: guest.name).find("label").click
    fill_in "search", with: ""
    assert_selector "[data-filter-target=list] li", minimum: 21
    assert_selector "input[value='#{guest.id}']:checked", visible: :all
    fill_in "search", with: "Jason"
    assert_selector "[data-filter-target=list] li", count: 1, text: "Jason"
    find("li", text: "Jason").find("label").click
    fill_in "search", with: "[]"
    assert_no_selector "[data-filter-target=list] li"
    find("#search").send_keys(:enter)
    room = rooms(:designers)
    assert_current_path room_path(room)
    assert_includes room.users.reload, guest
    assert_not_includes room.users, users(:jason)
  end
end
