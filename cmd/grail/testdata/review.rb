require "active_record"
require "pg"

url = ENV.fetch("GRAIL_TEST_URL")
options = PG::Connection.conninfo_parse(url).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
ActiveRecord::Base.connection.execute(<<~SQL)
  CREATE TABLE products (id bigserial PRIMARY KEY);
  CREATE TABLE reviews (id bigserial PRIMARY KEY, product_id bigint NOT NULL REFERENCES products);
SQL

class Product < ActiveRecord::Base
end

class Review < ActiveRecord::Base
  belongs_to :product, optional: false
  attr_accessor :competitor

  # Rails checks presence during validation. Interleave a delete before SQL.
  before_save do
    competitor&.exec_params("DELETE FROM products WHERE id=$1", [product_id])
  end
end

original = Product.create!
PG.connect(url) do |other|
  other.exec("SET lock_timeout = '1s'")
  [Review.new, Review.create!(product: original)].each do |review|
    review.product_id = -1
    raise "missing parent accepted" if review.valid? || !review.errors.of_kind?(:product, :blank)

    review.product_id = Product.create!.id
    review.competitor = other
    begin
      review.save!
      raise "write succeeded after deletion"
    rescue ActiveRecord::InvalidForeignKey
      raise "changed stored review" unless Review.pluck(:product_id) == [original.id]
    end
  end
end
