require "active_record"
require "pg"
require "json"

options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
ActiveRecord::Base.connection.execute(<<~SQL)
  CREATE TEMP TABLE categories(id integer PRIMARY KEY);
  CREATE TEMP TABLE products(id integer PRIMARY KEY, category_id integer);
  INSERT INTO categories VALUES(2);
  INSERT INTO products VALUES(1,2),(2,2),(3,NULL);
SQL

class Category < ActiveRecord::Base
  has_many :products, inverse_of: :category
end
class Product < ActiveRecord::Base
  belongs_to :category, inverse_of: :products
end

Product.columns
result = [Product.where(id: 1), Product.order(id: :desc)].map do |scope|
  owner = Category.find(2)
  queries = 0
  counter = ->(*args) { queries += 1 if args.last[:sql].start_with?("SELECT") }
  ActiveSupport::Notifications.subscribed(counter, "sql.active_record") do
    loader = ActiveRecord::Associations::Preloader
    loader.new(records: [owner], associations: :products, scope: scope).call
    first = owner.products.to_a
    loader.new(records: first, associations: { category: :products }).call
    again = first.first.category.products.to_a
    raise "lost inverse" unless first.all? { |p| p.category.equal?(owner) }
    raise "replaced products" unless first.map(&:object_id) == again.map(&:object_id)
    [queries, *again.map(&:id)]
  end
end
puts JSON.generate(result)
