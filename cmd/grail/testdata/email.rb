require "active_record"
require "pg"

options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
ActiveRecord::Base.connection.execute("CREATE TEMP TABLE users(id bigserial PRIMARY KEY, email_address text NOT NULL UNIQUE)")
class User < ActiveRecord::Base
  normalizes :email_address, with: ->(e) { e.strip.downcase }
end

raw = "\tAda@Example.ORG "
user = User.create!(email_address: raw)
trace = [user.email_address, User.find_by!(email_address: raw) == user, User.exists?(["email_address = ?", raw])]
user.update!(email_address: " Ada+Edit@Example.ORG ")
trace << user.reload.email_address
User.connection.execute("INSERT INTO users(email_address) VALUES ('Legacy@Example.ORG')")
legacy = User.last
trace << legacy.email_address << User.exists?(email_address: legacy.email_address)
other = User.create!(email_address: "other@example.org")
user.update!(email_address: " New@Example.ORG ")
begin
  other.update!(email_address: "NEW@example.org")
  raise "accepted normalized duplicate"
rescue ActiveRecord::RecordNotUnique
end
puts JSON.generate(trace)
