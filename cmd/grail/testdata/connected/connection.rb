require "active_record"
require "pg"

url = ENV.fetch("GRAIL_TEST_URL")
options = PG::Connection.conninfo_parse(url).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
