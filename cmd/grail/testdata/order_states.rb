require "active_record"
require "pg"

options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
ActiveRecord::Base.connection.execute(<<~SQL)
  CREATE TEMP TABLE orders(id bigserial PRIMARY KEY, number text, stage bigint DEFAULT 10, carrier text DEFAULT 'P')
SQL
class Order < ActiveRecord::Base
  enum :stage, { packed: 10, shipped: 30 }
  enum :carrier, { postal: "P", courier: "C" }
end

order = Order.new(number: "A")
trace = [order.stage, order.carrier]
order.save!
trace << order.reload.stage_before_type_cast << order.carrier_before_type_cast
[:stage, :carrier].each do |field|
  begin
    order.public_send("#{field}=", :unknown)
    raise "invalid assignment accepted"
  rescue ArgumentError
  end
end
raise unless order.packed? && order.postal? && !order.changed?
order.update!(stage: :shipped, carrier: :courier)
trace << order.reload.stage_before_type_cast << order.carrier_before_type_cast
Order.create!(number: "B", stage: nil, carrier: nil)
Order.connection.execute("INSERT INTO orders(number,stage,carrier) VALUES ('C',90,'X')")
future = Order.find_by!(number: "C")
raise unless future.stage.nil? && future.carrier.nil?
future.update!(number: "C2")
trace << future.reload.stage_before_type_cast << future.carrier_before_type_cast
[Order.shipped.courier, Order.not_shipped.not_courier, Order.where(stage: nil, carrier: nil),
 Order.where.not(stage: :shipped).where.not(carrier: :courier)].each do |scope|
  trace << scope.order(:number).pluck(:number)
end
puts JSON.generate(trace)
