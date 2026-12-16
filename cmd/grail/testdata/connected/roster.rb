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
  belongs_to :room, foreign_key: [:tenant_id, :room_id]
  has_one :host, through: :room
  belongs_to :channel, foreign_key: [:tenant_id, :code]
end

class Room
  belongs_to :host, class_name: "User", foreign_key: [:tenant_id, :host_id]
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

class User
  belongs_to :home, class_name: "Room", foreign_key: [:tenant_id, :home_id], optional: true
  has_one :home_feature, through: :home, source: :room_feature
end

class Channel
  has_many :room_features, foreign_key: [:tenant_id, :code]
end

class Subscription
  has_many :features, through: :channel, source: :room_features
end

# Ada has already been deleted. Cam, Dan and Bea have an enabled feature,
# no home and a disabled feature respectively.
users = User.order(:tenant_id, :id).preload(:home_feature).to_a
codes = users.map { |u| u.home_feature&.code }
raise codes.inspect unless codes == ["News", nil, nil]
dan = users.fetch(1)
dan.home_id = 2
raise "changed foreign key" unless dan.home_feature&.code == "NEWS"
dan.home_id = nil
raise "cleared foreign key" unless dan.home_feature.nil?

pairs = Subscription.joins(:features).order("subscriptions.id, room_features.room_id")
  .pluck("subscriptions.id", "room_features.room_id")
raise pairs.inspect unless pairs == [[1,1], [2,1], [3,1], [3,2], [5,1], [6,1]]

subscription = Subscription.find(6)
raise "initial features" unless subscription.features.map(&:room_id) == [1]
subscription.code = "Private"
raise "stale features" unless subscription.features.to_a.empty?

hosts = RoomFeature.order(:tenant_id, :room_id).preload(:host).map { |f| f.host&.name }
raise hosts.inspect unless hosts == %w[Cam Cam Bea Bea]
