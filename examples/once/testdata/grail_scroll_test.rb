require "application_system_test_case"

class GrailScrollTest < ApplicationSystemTestCase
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
