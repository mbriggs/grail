require "test_helper"

class GrailRoomQueriesTest < ActionDispatch::IntegrationTest
  test "render one page of posts and boosts with distinct emoji" do
    sign_in :david
    room = Rooms::Open.create!(name: "Timeline", creator: users(:david))
    room.memberships.grant_to(User.active)
    blob = custom_emojis(:campfire).image.blob
    people = [users(:david), users(:jason)]
    posts = 1.upto(83).map do |n|
      code = "item#{n}"
      emoji = CustomEmoji.new(name: code, creator: people.first)
      emoji.save!(validate: false)
      ActiveStorage::Attachment.create!(name: "image", record: emoji, blob: blob)
      message = room.messages.create!(body: "Hello :#{code}:", creator: people[n % 2], client_message_id: code)
      message.boosts.create!(content: ":#{code}:", booster: people[1 - n % 2])
      check_page(room_url(room), [1, n - 39].max..n) if [1, 20, 40, 41].include?(n)
      message
    end
    path = room_at_message_path(room, posts[41])
    check_page(path, 2..82)
    posts[41].destroy!
    check_page(path, 44..83)
  end

  test "page around a message with tied timestamps" do
    room = Rooms::Open.create!(name: "Ties", creator: users(:david))
    stamp = Time.current
    Message.insert_all!(1.upto(4001).map do |i|
      { room_id: room.id, creator_id: users(:david).id, client_message_id: "tie-#{i}", created_at: stamp }
    end)
    anchor = room.messages.find_by!(client_message_id: "tie-2001")
    assert_equal 4001, room.messages.where(created_at: anchor.created_at).count
    assert_equal [anchor], room.messages.page_around(anchor)
  end

  private
    def check_page(path, visible)
      2.times do |i|
        sql = []
        listener = lambda do |event|
          payload = event.payload
          sql << payload[:sql] unless payload[:cached] || payload[:name] == "SCHEMA"
        end
        ActiveSupport::Notifications.subscribed(listener, "sql.active_record") { get path }
        assert_response :ok
        count = visible.size
        assert_select ".message__body img.custom-emoji", count: 2 * count
        assert_select ".boost img.custom-emoji", count: count
        assert_equal visible.map { |id| ":item#{id}:" }, css_select(".boost img.custom-emoji").map { it["alt"] }
        puts "page=#{visible} pass=#{i} sql=#{sql.size} catalog=#{sql.count { |query| query.include?('FROM "custom_emojis"') }}"
      end
    end
end
