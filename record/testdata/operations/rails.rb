# Run with the local Rails checkout on the load path and disposable PostgreSQL.
require "active_record"
require "pg"
options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
ActiveRecord::Base.connection.execute(<<~SQL)
  CREATE TEMP TABLE orders(id integer PRIMARY KEY);
  CREATE TEMP TABLE lines(id integer PRIMARY KEY, order_id integer, units integer);
  INSERT INTO orders VALUES(1);
  INSERT INTO lines VALUES(1,1,2),(2,1,3);
SQL
class Line < ActiveRecord::Base
  validates :units, presence: true
end
class Order < ActiveRecord::Base
  has_many :lines
  accepts_nested_attributes_for :lines, allow_destroy: true
end

casts = [:missing, nil, "", " ", "0", "2", "bad", "4"].map do |raw|
  line = Line.find(1)
  line.units = raw unless raw == :missing
  [line.units, line.units_changed?, line.valid?]
end
raise casts.inspect unless casts == [
  [2, false, true], [nil, true, false], [nil, true, false], [nil, true, false],
  [0, true, true], [2, false, true], [0, true, true], [4, true, true]
]

nested = [{}, {lines_attributes: []}, {lines_attributes: [{id: "1", units: "4"}]}].map do |params|
  order = Order.find(1)
  order.update!(params)
  order.lines.order(:id).pluck(:id, :units)
end
raise nested.inspect unless nested == [[[1, 2], [2, 3]], [[1, 2], [2, 3]], [[1, 4], [2, 3]]]
p ["Rails", casts, nested]
