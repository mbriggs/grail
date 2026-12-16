require "active_record"
require "pg"

options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
ActiveRecord::Base.connection.execute(<<~SQL)
  CREATE TEMP TABLE warehouses(region text, code text, PRIMARY KEY(region, code));
  CREATE TEMP TABLE placements(id serial PRIMARY KEY, product_id integer, region text, warehouse_code text, aisle text,
    FOREIGN KEY(region, warehouse_code) REFERENCES warehouses, UNIQUE(product_id, region, warehouse_code));
  INSERT INTO warehouses VALUES ('CA','A'),('US','B'),('CA','B');
  INSERT INTO placements(product_id,region,warehouse_code,aisle) VALUES (1,'CA','A','4'),(1,'US','B','1'),(2,'CA','A','2');
SQL
class Warehouse < ActiveRecord::Base
  self.primary_key = [:region, :code]
  has_many :placements, foreign_key: [:region, :warehouse_code]
end
class Placement < ActiveRecord::Base; end

owner = Warehouse.find(["CA", "B"])
def open_slot(owner, suggestion)
  owner.placements.create_with(aisle: suggestion).find_or_initialize_by(product_id: 1)
end
def snapshot(row)
  [row.new_record?, row.product_id, row.region, row.warehouse_code, row.aisle, Placement.count]
end
first = open_slot(owner, "7")
second = open_slot(owner, "8")
trace = [snapshot(first), snapshot(second)]
first.aisle = "9"
first.save!
trace << snapshot(open_slot(owner, "10"))
begin
  second.save!
rescue ActiveRecord::RecordNotUnique
  trace << "conflict"
end
trace << snapshot(open_slot(owner, "11"))
puts JSON.generate(trace)
