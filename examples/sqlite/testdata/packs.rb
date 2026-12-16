require "active_record"
require "pg"
require "rack/utils"

options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
ActiveRecord::Base.connection.execute(<<~SQL)
  CREATE TEMP TABLE products(id integer PRIMARY KEY);
  CREATE TEMP TABLE packs(id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, product_id integer, label text, units integer);
  INSERT INTO products VALUES(1),(2);
  INSERT INTO packs(product_id,label,units) VALUES(1,'Pair',2),(1,'Tray',6),(2,'Other',8);
SQL
class Product < ActiveRecord::Base
  has_many :packs
  accepts_nested_attributes_for :packs, allow_destroy: true, reject_if: :all_blank, limit: 32
end
class Pack < ActiveRecord::Base
  validates :label, presence: true
  validates :units, numericality: { only_integer: true, greater_than: 0 }
end

results = JSON.parse(STDIN.read).map do |query|
  product = Product.find(1)
  params = Rack::Utils.parse_nested_query(query).fetch("product")
  status = begin
    product.update(params.slice("packs_attributes")) ? 303 : 422
  rescue ActiveRecord::RecordNotFound, ActiveRecord::NestedAttributes::TooManyRecords
    409
  end
  [status, Pack.order(:product_id, :label).pluck(:product_id, :label, :units)]
end
puts JSON.generate(results)
