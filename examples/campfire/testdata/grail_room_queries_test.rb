require "test_helper"

class GrailRoomQueriesTest < ActionDispatch::IntegrationTest
  test "render one page of posts and boosts with distinct emoji" do
    sign_in :david
    room = Rooms::Open.create!(name: "Timeline", creator: users(:david))
    room.memberships.grant_to(User.active)
    blob = custom_emojis(:campfire).image.blob
    people = [users(:david), users(:jason)]
    1.upto(41) do |n|
      code = "item#{n}"
      emoji = CustomEmoji.new(name: code, creator: people.first)
      emoji.save!(validate: false)
      ActiveStorage::Attachment.create!(name: "image", record: emoji, blob: blob)
      message = room.messages.create!(body: "Hello :#{code}:", creator: people[n % 2], client_message_id: code)
      message.boosts.create!(content: ":#{code}:", booster: people[1 - n % 2])
      next unless [1, 20, 40, 41].include?(n)
      2.times do |i|
        sql = []
        listener = lambda do |event|
          payload = event.payload
          sql << payload[:sql] unless payload[:cached] || payload[:name] == "SCHEMA"
        end
        ActiveSupport::Notifications.subscribed(listener, "sql.active_record") { get room_url(room) }
        assert_response :ok
        count = [n, 40].min
        assert_select ".message__body img.custom-emoji", count: 2 * count
        assert_select ".boost img.custom-emoji", count: count
        puts "page=#{n} pass=#{i} sql=#{sql.size} catalog=#{sql.count { |query| query.include?('FROM "custom_emojis"') }}"
      end
    end
  end
end
