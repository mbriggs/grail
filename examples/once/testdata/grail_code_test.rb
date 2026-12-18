require "application_system_test_case"

class GrailCodeTest < ApplicationSystemTestCase
  test "room formats plain code and keeps markup in mixed blocks" do
    room = rooms(:designers)
    message = room.messages.create!(creator: users(:david), body:
      '<pre data-language="go">package main<br>func hello() {}</pre><pre>one<br><strong>two</strong></pre>')
    sign_in "jz@37signals.com"
    join_room room
    within_message message do
      assert_selector "pre.language-go .hljs-keyword", text: "package"
      assert_equal "package main\nfunc hello() {}", find("pre.hljs")[:textContent]
      assert_selector "pre strong", text: "two"
      assert_no_selector "pre br"
    end
  end
end
