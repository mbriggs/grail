require "active_record"
require "pg"

options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))

class Product < ActiveRecord::Base; end
class Subscriber < ActiveRecord::Base
  has_secure_token on: :create
end
class EarlySubscriber < ActiveRecord::Base
  self.table_name = "subscribers"
  has_secure_token on: :initialize
end

product = Product.create!(name: "Tea")
raise unless EarlySubscriber.new.token.size == 24
row = Subscriber.new(product_id: product.id, email: "reader@example.org")
raise if row.token
row.save!
old = row.token
raise unless old.size == 24
Subscriber.transaction do
  row.regenerate_token
  raise if row.token == old
  raise ActiveRecord::Rollback
end
raise unless row.reload.token == old
row.regenerate_token
raise if row.token == old
custom = Subscriber.create!(product_id: product.id, email: "other@example.org", token: "supplied")
raise unless custom.reload.token == "supplied"
begin
  Subscriber.create!(product_id: product.id, email: "duplicate@example.org", token: row.token)
  raise "duplicate accepted"
rescue ActiveRecord::RecordNotUnique
end
puts JSON.generate(product: product.id, previous: old, current: row.token)
