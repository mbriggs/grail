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
