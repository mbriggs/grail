require "application_system_test_case"
class GrailRoomJumpTest < ApplicationSystemTestCase
  test "jump to the newest message without replacing the composer" do
    sign_in "jz@37signals.com"
    room = rooms(:designers)
    120.times { |i| room.messages.create!(creator: users(:kevin), body: "Earlier #{i+1}", client_message_id: "earlier-#{i}") }
    visit room_at_message_url(room, messages(:first))
    wait_for_cable_connection
    fill_in_rich_text_area "message_body", with: "Draft before jump"
    composer = find("lexxy-editor [contenteditable=true]", text: "Draft before jump")
    page.execute_script("arguments[0].dataset.original = 'true'", composer)
    Turbo::StreamsChannel.broadcast_stream_to room, :messages, content: <<~HTML
      <turbo-stream action="append" target="#{dom_id(room, :messages)}"><template>
        <div class="message message--formatted" id="message_990009" data-message-id="990009" data-sort-value="9999999999"><div class="message__body">Arriving</div></div>
      </template></turbo-stream>
    HTML
    find(".message-area__return-to-latest").click
    assert_message_text "Earlier 120"
    assert_selector "lexxy-editor [data-original=true]", text: "Draft before jump"
  end
end
