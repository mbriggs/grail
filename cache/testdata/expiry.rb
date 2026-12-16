require "active_record"
require "pg"

options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))

module SolidCache
  class Entry < ActiveRecord::Base
    self.table_name = "expiry_trace"
  end
end
require "solid_cache/entry/expiration"
SolidCache::Entry.include(SolidCache::Entry::Expiration)

# Copy the same timestamps and insertion order without touching Grail's rows.
ActiveRecord::Base.with_connection do |db|
  db.execute("CREATE TEMP TABLE expiry_trace AS SELECT id,created_at FROM grail_cache.entries")
  db.execute("ALTER TABLE expiry_trace ADD PRIMARY KEY (id)")
  [2, 1].each do |batch|
    SolidCache::Entry.expire(batch, max_age: 3600, max_entries: nil, max_size: nil)
    puts SolidCache::Entry.order(:id).pluck(:id).join(",")
  end
end

require "solid_cache/store/expiry"

# Run scheduled work synchronously so only the choice of victims varies.
class LabelStore < ActiveSupport::Cache::Store
  include SolidCache::Store::Expiry

  def expire_later
    SolidCache::Entry.expire(expiry_batch_size, max_age: max_age, max_entries: nil, max_size: nil)
  end
end

ActiveRecord::Base.with_connection do |db|
  db.execute("TRUNCATE expiry_trace")
  db.execute("INSERT INTO expiry_trace SELECT n, now()-interval '2 hours' FROM generate_series(1,24)n")
  store = LabelStore.new(expiry_batch_size: 4, max_age: 3600)
  3.times do |i|
    start = 25 + 4*i
    db.execute("INSERT INTO expiry_trace SELECT n, now() FROM generate_series(#{start},#{start+3})n")
    store.track_writes(4)
    puts [SolidCache::Entry.where("id <= 24").count, SolidCache::Entry.where("id > 24").count].join(",")
  end
end
