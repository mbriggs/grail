require "active_record"
require "active_support/testing/time_helpers"
require "pg"

include ActiveSupport::Testing::TimeHelpers
options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
ActiveRecord::Base.connection.execute(<<~SQL)
  CREATE TEMP TABLE users(id bigserial PRIMARY KEY, email_address text, password_digest text);
  CREATE TEMP TABLE sessions(user_id bigint REFERENCES users);
SQL

class User < ActiveRecord::Base
  self.generated_token_verifier = ActiveSupport::MessageVerifier.new("a" * 32, serializer: JSON)
  def self.policy(purpose, lifetime)
    generates_token_for(purpose, expires_in: lifetime) do
      Digest::SHA256.hexdigest([email_address, password_digest].join("\0"))
    end
  end
end

user = User.create!(email_address: "blocked@example.org", password_digest: "original")
User.policy(:reset, 1.hour)
old = user.generate_token_for(:reset)
User.policy(:reset, 15.minutes)
User.policy(:change_email, 15.minutes)
link = user.generate_token_for(:reset)
trace = []
check = lambda do |step, token = link|
  valid = User.find_by_token_for(:reset, token) == user
  trace << "#{step}=#{valid ? 'yes' : 'no'}"
end
check.call("issued")
User.connection.execute("INSERT INTO sessions VALUES (#{user.id})")
check.call("session")
check.call("other-purpose", user.generate_token_for(:change_email))
check.call("other-lifetime", old)
travel(16.minutes) { check.call("expired") }
user.update!(email_address: "blocked-changed@example.org")
check.call("changed-email")
user.update!(email_address: "blocked@example.org")
check.call("restored-email")
User.transaction do
  user.update!(password_digest: "replacement")
  raise if User.find_by_token_for(:reset, link)
  raise ActiveRecord::Rollback
end
check.call("rollback")
user.reload.update!(password_digest: "changed")
check.call("changed-password")
puts trace.join(",")
