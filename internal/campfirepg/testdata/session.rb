require "active_record"
require "pg"
require "json"

options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))

class User < ActiveRecord::Base
end

class Session < ActiveRecord::Base
  belongs_to :user
end

digest = Session.sole.token_digest
results = %w[active banned deactivated].map do |status|
  User.update_all(status: status)
  statements = []
  trace = ->(*args) {
    payload = args.last
    statements << payload[:sql] unless payload[:name] == "SCHEMA"
  }
  row = ActiveSupport::Notifications.subscribed(trace, "sql.active_record") do
    Session.eager_load(:user).where(users: { status: "active" }).find_by(token_digest: digest)
  end
  raise "expected one joined read" unless statements.one? && statements.first.include?("JOIN")
  raise "missing owner" if row && (!row.association(:user).loaded? || row.user.id != row.user_id)
  !row.nil?
end
puts JSON.generate(results)
