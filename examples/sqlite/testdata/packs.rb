require "active_record"
require "pg"
require "rack/utils"

options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
ActiveRecord::Base.connection.execute(<<~SQL)
  CREATE TEMP TABLE products(id integer PRIMARY KEY);
  CREATE TEMP TABLE packs(id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, product_id integer, label text, units integer);
  CREATE TEMP TABLE barcodes(id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, pack_id integer REFERENCES packs ON DELETE CASCADE, code text);
  INSERT INTO products VALUES(1),(2);
  INSERT INTO packs(product_id,label,units) VALUES(1,'Pair',2),(1,'Tray',6),(2,'Other',8);
  INSERT INTO barcodes(pack_id,code) VALUES(1,'001'),(2,'002'),(3,'003');
SQL
class Product < ActiveRecord::Base
  has_many :packs
  accepts_nested_attributes_for :packs, allow_destroy: true, reject_if: :all_blank, limit: 32
end
class Pack < ActiveRecord::Base
  has_many :barcodes
  accepts_nested_attributes_for :barcodes, allow_destroy: true, reject_if: :all_blank, limit: 8
  validates :label, presence: true
  validates :units, numericality: { only_integer: true, greater_than: 0 }
end

class Barcode < ActiveRecord::Base
  validates :code, format: { with: /\A[0-9]{1,32}\z/ }
end

results = JSON.parse(STDIN.read).map do |query|
  product = Product.find(1)
  params = Rack::Utils.parse_nested_query(query).fetch("product")
  status = begin
    product.update(params.slice("packs_attributes")) ? 303 : 422
  rescue ActiveRecord::RecordNotFound, ActiveRecord::NestedAttributes::TooManyRecords
    409
  end
  rows = Pack.order(:product_id, :label).map do |pack|
    [pack.product_id, pack.label, pack.units, pack.barcodes.order(:code).pluck(:code)]
  end
  [status, rows]
end
puts JSON.generate(results)
