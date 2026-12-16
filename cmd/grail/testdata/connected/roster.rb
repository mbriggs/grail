require "active_record"
require "pg"

url = ENV.fetch("GRAIL_TEST_URL")
options = PG::Connection.conninfo_parse(url).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))

class Room < ActiveRecord::Base
  has_many :memberships, foreign_key: [:tenant_id, :room_id]
  has_many :users, through: :memberships
end

class Membership < ActiveRecord::Base
  belongs_to :user, foreign_key: [:tenant_id, :user_id]
end

class User < ActiveRecord::Base
end

PG.connect(url) do |writer|
  [false, true].each do |remove|
    reads = []
    observer = lambda do |event|
      table = event.payload[:sql][/FROM "(rooms|memberships|users)"/, 1]
      next unless table
      reads << table
      if remove && table == "memberships"
        writer.exec("DELETE FROM users WHERE tenant_id=1 AND id=1")
      end
    end
    ActiveSupport::Notifications.subscribed(observer, "sql.active_record") do
      rooms = Room.order(:tenant_id, :id).preload(:memberships, :users).to_a
      raise "links" unless rooms.map { |r| r.memberships.size } == [1, 2, 1, 1, 0]
      names = rooms.map { |r| r.users.map(&:name).sort }
      expected = remove ? [[], ["Cam"]] : [["Ada"], ["Ada", "Cam"]]
      raise names.inspect unless names == expected + [["Bea"], ["Bea"], []]
      raise reads.inspect unless reads == %w[rooms memberships users]
    end
  end
end

class Channel < ActiveRecord::Base
end

class Subscription < ActiveRecord::Base
  belongs_to :channel, -> { where(visible: 1) }, foreign_key: [:tenant_id, :code]
end

# PostgreSQL matches these spellings. The pinned Rails preloader then
# groups the rows by Ruby keys, losing all but the exact spelling.
reads = []
observer = lambda do |event|
  table = event.payload[:sql][/FROM "(subscriptions|channels)"/, 1]
  reads << table if table
end
ActiveSupport::Notifications.subscribed(observer, "sql.active_record") do
  rows = Subscription.left_joins(:channel).order(:id).pluck("subscriptions.code", "channels.code")
  expected = [["news", "News"], ["NEWS", "News"], ["news", "NEWS"],
              ["private", nil], ["news", "News"], ["News", "News"]]
  raise rows.inspect unless rows == expected
  raise reads.inspect unless reads == %w[subscriptions]

  reads.clear
  loaded = Subscription.order(:id).preload(:channel).map { |s| s.channel&.code }
  raise loaded.inspect unless loaded == [nil, nil, nil, nil, nil, "News"]
  raise reads.inspect unless reads == %w[subscriptions channels]
end

class RoomFeature < ActiveRecord::Base
  belongs_to :channel, foreign_key: [:tenant_id, :code]
end

class Room
  has_one :room_feature, -> { where(enabled: 1) }, foreign_key: [:tenant_id, :room_id]
  has_one :featured_channel, -> { where(visible: 1) }, through: :room_feature, source: :channel
end

reads.clear
observer = lambda do |event|
  table = event.payload[:sql][/FROM "(rooms|room_features|channels)"/, 1]
  reads << table if table
end
ActiveSupport::Notifications.subscribed(observer, "sql.active_record") do
  rooms = Room.order(:tenant_id, :id).preload(:featured_channel).to_a
  codes = rooms.map { |r| r.featured_channel&.code }
  raise codes.inspect unless codes == ["News", nil, nil, "NEWS", nil]
  # The target scope brings channels into the intermediate query.
  raise reads.inspect unless reads == %w[rooms room_features]
end
