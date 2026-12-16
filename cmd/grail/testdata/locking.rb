require "active_record"
require "pg"

options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
ActiveRecord::Base.connection.execute("CREATE TEMP TABLE orders(id bigserial PRIMARY KEY, name text, lock_version integer NOT NULL DEFAULT 0)")
class Order < ActiveRecord::Base; end

# Simulate each controller looking up the row again at submission.
order = Order.create!(name: "draft")
version = order.lock_version.to_s
order.update!(name: "saved")
[:changed, :same, :delete].each do |action|
  row = Order.find(order.id)
  row.lock_version = version
  begin
    action == :delete ? row.destroy! : row.update!(name: action == :same ? "saved" : "other")
    raise "accepted stale #{action}"
  rescue ActiveRecord::StaleObjectError
    raise "stale write persisted" unless order.reload.name == "saved" && order.lock_version == 1
  end
end
order.reload.update!(name: "saved", lock_version: "1")
raise "unchanged edit bumped version" unless order.reload.lock_version == 1
order.reload.update!(name: "omitted")
raise "omitted version" unless order.reload.lock_version == 2
order.destroy!
begin
  Order.find(order.id)
  raise "deleted order found"
rescue ActiveRecord::RecordNotFound
end
