# Compare the Action Text batch lookup, before any per-node fallbacks.
require "active_record"
require "pg"
require "globalid"
require "nokogiri"
require "action_text/deprecator"
require "action_text/attachable"
require "action_text/fragment"

GlobalID.app = "campfire"
SignedGlobalID.verifier = ActiveSupport::MessageVerifier.new(
  "0123456789abcdef0123456789abcdef", digest: "SHA256", serializer: :json, url_safe: true)
options = PG::Connection.conninfo_parse(ENV.fetch("INLINE_DATABASE")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))

class User < ActiveRecord::Base
  def label = "@#{name}"
end

class CustomEmoji < ActiveRecord::Base
  self.table_name = "custom_emojis"
  def label = ":#{name}:"
end

fragment = ActionText::Fragment.wrap(Nokogiri::HTML5.fragment(STDIN.read))
ids = fragment.find_all("action-text-attachment").map { |node| node["sgid"] }
resolved = ActionText::Attachable.from_attachable_sgids(ids)
records = ids.map { |id| resolved[id] }
members = ActiveRecord::Base.connection.select_values("SELECT user_id FROM memberships WHERE room_id = 1")
puts JSON.generate(labels: records.map { |r| r&.label.to_s }, recipients: records.grep(User).uniq.map(&:id) & members)
