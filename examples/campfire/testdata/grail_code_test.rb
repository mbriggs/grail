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
      reveal_message_actions
      find("[aria-label='Reply']").click
    end
    assert_selector "#composer blockquote", text: "package main"
    draft = evaluate_script("document.querySelector('#composer lexxy-editor').value")
    assert_includes draft, "package main<br>func hello() {}"
    assert_not_includes draft, "hljs"
    join_room rooms(:hq)
    assert_no_selector "#composer blockquote"
    join_room room
    assert_selector "#composer blockquote", text: "package main"
    click_on "send"
    assert_selector ".message[data-message-id] blockquote", text: "package main"
    quote = find(".message[data-message-id] blockquote")
    assert_equal "package main\nfunc hello() {}", quote.find("pre.language-go")[:textContent]
    assert_equal "one\ntwo", quote.all("pre").last[:textContent]
    assert_selector ".message[data-message-id] cite", text: "David #"
  end
end
