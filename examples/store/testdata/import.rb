require "active_record"
require "pg"

url = ENV.fetch("GRAIL_TEST_URL")
options = PG::Connection.conninfo_parse(url).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))

class Product < ActiveRecord::Base
  has_many :subscribers
end

class Subscriber < ActiveRecord::Base
end

PG.connect(url) do |other|
  %w[global email-only guarded owner-key].each do |mode|
    a, b = Product.create!([{name: "Tea"}, {name: "Coffee"}])
    original = a.subscribers.create!(email: "old@example.org", token: mode)
    batch = [{email: "new@example.org", token: "fresh-#{mode}"}, {email: "edit@example.org", token: mode}]
    options = {unique_by: :token, returning: %i[token]}
    expected = [a.id, "edit@example.org", 2]
    case mode
    when "email-only"
      options[:update_only] = [:email]
      expected = [b.id, "edit@example.org", 1]
    when "guarded"
      options[:on_duplicate] = Arel.sql("email = excluded.email WHERE subscribers.product_id = excluded.product_id")
      expected = [b.id, original.email, 0]
    when "owner-key"
      options[:unique_by] = %i[product_id email]
      batch.last.replace(email: original.email, token: "replacement")
      expected = [b.id, original.email, 2]
    end
    other.exec_params("UPDATE subscribers SET product_id=$1 WHERE id=$2", [b.id, original.id])
    Subscriber.transaction do
      rows = a.subscribers.upsert_all(batch, **options).rows
      raise mode unless rows.flatten.sort == (mode == "guarded" ? ["fresh-#{mode}"] : batch.map { |row| row[:token] }.sort)
      raise ActiveRecord::Rollback if rows.size != batch.size
    end
    original.reload
    raise mode unless [original.product_id, original.email, a.subscribers.count] == expected
  end
end
