require "application_system_test_case"

class GrailCodeTest < ApplicationSystemTestCase
  test "only exact control or command enter submits an edit" do
    sign_in users(:david).email_address
    room = rooms(:designers)
    message = room.messages.create!(creator: users(:david), body: "Edit this")
    [edit_account_custom_styles_path, edit_room_message_path(room, message)].each do |path|
      visit path
      form = find("form[data-action*='keydown.ctrl+enter']")
      assert_equal [0, 1], form.evaluate_script(<<~JS)
        (() => {
          const saves = []
          const keys = [{ctrlKey:true}, {metaKey:true}, {ctrlKey:true,shiftKey:true},
                        {metaKey:true,altKey:true}, {ctrlKey:true,metaKey:true}]
          keys.forEach((options, index) => {
            this.requestSubmit = () => saves.push(index)
            this.dispatchEvent(new KeyboardEvent("keydown",{key:"Enter",bubbles:true,cancelable:true,...options}))
          })
          return saves
        })()
      JS
    end
  end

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
