require "active_record"
require "pg"

options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
ActiveRecord::Base.connection.execute(<<~SQL)
  CREATE TEMP TABLE warehouses(region text, code text, PRIMARY KEY(region, code));
  CREATE TEMP TABLE products(id bigint PRIMARY KEY);
  INSERT INTO warehouses VALUES ('CA','A'),('US','B');
  INSERT INTO products VALUES (1),(2);
SQL
class Warehouse < ActiveRecord::Base
  self.primary_key = [:region, :code]
end
class Product < ActiveRecord::Base; end

config = { digest: "SHA256", serializer: JSON, url_safe: true }
verifier = ActiveSupport::MessageVerifier.new("b" * 32, **config)
verifier.rotate("a" * 32, **config)
ActiveRecord::Base.signed_id_verifier = verifier
warehouse = Warehouse.find(["CA", "A"])
product = Product.find(1)
def resolve(warehouses, products, ids)
  rotated = false
  options = { purpose: :placement, on_rotation: -> { rotated = true } }
  w = warehouses.find_signed(ids.fetch("Warehouse"), **options)
  p = products.find_signed(ids.fetch("Product"), **options)
  w && p && [w.id, p.id, rotated]
end
fresh, old, expired = JSON.parse(STDIN.read)
trace = [fresh, old, expired].map { |ids| resolve(Warehouse, Product, ids) }
trace << resolve(Warehouse.where(region: "US"), Product, fresh)
trace << resolve(Warehouse, Product.where(id: 2), fresh)
raise if Product.find_signed(fresh.fetch("Product"), purpose: :restock)
raise if Warehouse.find_signed(fresh.fetch("Product"), purpose: :placement)
tokens = [true, false].map do |modern|
  ActiveSupport::Messages::Metadata.use_message_serializer_for_metadata = modern
  opts = { purpose: :placement, expires_at: Time.utc(2099) }
  { Warehouse: warehouse.signed_id(**opts), Product: product.signed_id(**opts) }
end
product.destroy!
trace << resolve(Warehouse, Product, fresh)
puts JSON.generate(trace: trace, tokens: tokens)
