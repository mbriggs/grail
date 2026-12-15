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
  has_many :boosts, -> { order(:created_at, :id) }
end

page = Message.where(room_id: 1).order(:created_at, :id).offset(1960).limit(81)
rows = page.preload(:creator, boosts: :booster).strict_loading.map do |message|
  [message.id, message.creator.id, *message.boosts.flat_map { |boost| [boost.id, boost.booster.id] }]
end
puts JSON.generate(rows)
