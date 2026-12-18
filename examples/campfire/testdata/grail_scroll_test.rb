require "application_system_test_case"

class GrailScrollTest < ApplicationSystemTestCase
  test "returning to a desktop draft resumes typing at the end" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    type_in_composer "Still writing"
    join_room rooms(:hq)
    assert_composer_empty
    join_room rooms(:designers)
    assert_composer_text "Still writing"
    page.driver.browser.action.send_keys(" after switching").perform
    assert_composer_text "Still writing after switching"
  end

  test "boost suggestions open below when there is space and stop at the ends" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    within_message messages(:third) do
      reveal_message_actions
      click_on "New boost"
      fill_in "boost[content]", with: ":camp"
      assert_selector "[role=option]", count: 2
      input = find_field("boost[content]")
      assert_operator find("[role=listbox]").native.rect.y, :>, input.native.rect.y
      first, last = all("[role=option]").map { |item| item[:id] }
      [[:up, first], [:down, last], [:down, last], [:up, first]].each do |key, id|
        input.send_keys key
        assert_equal id, input["aria-activedescendant"]
      end
    end
  end

  test "reconnecting keeps the conversation when both visible edges were deleted" do
    sign_in "jz@37signals.com"
    room = rooms(:designers)
    posts = 100.times.map do |i|
      room.messages.create!(body: "Reading #{i}", creator: users(:kevin), client_message_id: "reading-#{i}")
    end
    visit room_at_message_path(room, posts[42])
    wait_for_cable_connection
    assert_selector "##{dom_id(posts[42])}.search-highlight"
    first, last = evaluate_script <<~JS
      (() => {
        const list = document.querySelector(".messages")
        const visible = [...list.querySelectorAll(".message")].filter(post =>
          post.getBoundingClientRect().bottom > list.getBoundingClientRect().top &&
          post.getBoundingClientRect().top < list.getBoundingClientRect().bottom)
        return [visible[0],visible.at(-1)].map(post => post.dataset.messageId)
      })()
    JS
    keep_cable_down
    ActionCable.server.remote_connections.where(current_user: users(:jz)).disconnect(reconnect: true)
    assert_no_selector "turbo-cable-stream-source[connected]", visible: false, wait: 10
    room.messages.find(first, last).each(&:destroy!)
    let_cable_up
    assert_no_selector "#message_#{first}", visible: :all
    assert_no_selector "#message_#{last}", visible: :all
    assert_message_text "Reading 42"
    visit room_at_message_path(room, first)
    assert_message_text "Reading 99"
    assert_no_selector ".search-highlight"
  end

  test "an edit above the reader keeps the following post in place" do
    sign_in "jz@37signals.com"
    room = rooms(:designers)
    posts = 34.times.map do |i|
      room.messages.create!(body: "Post #{i}", creator: users(:kevin), client_message_id: "scroll-#{i}")
    end
    join_room room
    assert_message_text "Post 33"
    reading = dom_id(posts[24])
    target = dom_id(posts[23], :presentation)
    execute_script <<~JS, reading
      document.querySelector('[data-controller~="maintain-scroll"]').style.overflowAnchor = "none"
      document.getElementById(arguments[0]).scrollIntoView({block: "center", behavior: "instant"})
    JS
    top = -> { evaluate_script("document.getElementById('#{reading}').getBoundingClientRect().top") }
    before = top.call
    execute_script <<~JS
      Turbo.renderStreamMessage('<turbo-stream action="replace" target="#{target}" maintain_scroll><template><div id="#{target}" style="height:140px">Expanded post</div></template></turbo-stream>')
    JS
    assert_selector "##{target}", text: "Expanded post"
    assert_in_delta before, top.call, 2
  end
end
