require "active_record"
require "pg"
require "rack/utils"

options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
ActiveRecord::Base.connection.execute(<<~SQL)
  CREATE TEMP TABLE products(id integer PRIMARY KEY, name text);
  CREATE TEMP TABLE photos(product_id integer PRIMARY KEY REFERENCES products, caption text);
  INSERT INTO products VALUES(1,'Tea'), (2,'Tea refill');
  INSERT INTO photos VALUES(2,'Private');
SQL

class Product < ActiveRecord::Base
  has_one :photo
  accepts_nested_attributes_for :photo, update_only: true, allow_destroy: true
end

class Photo < ActiveRecord::Base
  self.primary_key = "product_id"
  validates :caption, length: { maximum: 1024 }
end

puts JSON.generate(JSON.parse(STDIN.read).map do |query|
  fields = Rack::Utils.parse_nested_query(query)
  status = begin
    Product.find(1).update(fields.fetch("product").merge(name: fields.fetch("name"))) ? 303 : 422
  rescue ActiveRecord::RecordNotFound
    409
  end
  [status, Product.find(1).name, Photo.order(:product_id).pluck(:product_id, :caption)]
end)
