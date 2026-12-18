require "active_record"
require "pg"
require "json"

options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))

class User < ActiveRecord::Base
end

class Boost < ActiveRecord::Base
  belongs_to :booster, class_name: "User"
end

class Message < ActiveRecord::Base
  belongs_to :creator, class_name: "User"
  has_many :boosts
end

# Campfire's Message::Pagination loads the two sides separately.
room = Message.where(room_id: 1).order(:created_at).preload(:creator, boosts: :booster).strict_loading
anchor = room.find(43)
before = room.where("created_at < ?", anchor.created_at).last(40)
after = room.where("created_at > ?", anchor.created_at).first(40)
puts JSON.generate((before + [anchor] + after).map do |message|
  boosts = message.boosts.sort_by(&:created_at)
  [message.id, message.creator.id, *boosts.flat_map { |boost| [boost.id, boost.booster.id] }]
end)
