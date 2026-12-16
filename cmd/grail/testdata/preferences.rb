require "active_record"
require "pg"

options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
ActiveRecord::Base.connection.execute(<<~SQL)
  CREATE TEMP TABLE order_preferences(order_id bigint PRIMARY KEY, note text, settings jsonb, lock_version bigint NOT NULL DEFAULT 0)
SQL
class OrderPreference < ActiveRecord::Base
  self.primary_key = "order_id"
  store_accessor :settings, :gift, :receipt
end

p = OrderPreference.create!(order_id: 1).reload
trace = [p.gift, p.changed?]
p.update!(note: "leave at door")
trace << p.reload.settings&.sort&.to_h
p.gift = true
trace << p.gift_change << p.receipt_changed?
p.gift = nil
trace << p.gift_changed? << p.settings_changed? << p.settings
p.save!
trace << p.saved_change_to_gift?
p.update!(settings: {gift: false, future: {id: 9007199254740993}})
stale = OrderPreference.find(p.order_id)
p.reload
p.receipt = nil
trace << p.settings.key?("receipt")
p.gift = true
p.gift = false
trace << p.changed?
p.gift = true
trace << p.gift_change << p.receipt_changed?
p.save!
trace << p.saved_change_to_gift << p.gift_changed?
begin
  stale.update!(receipt: true)
  raise "overwrote concurrent preference"
rescue ActiveRecord::StaleObjectError
end
trace << p.reload.settings&.sort&.to_h
p.receipt = false
p.save!
trace << p.saved_change_to_receipt << p.saved_change_to_gift?
puts JSON.generate(trace)
