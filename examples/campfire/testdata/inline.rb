# Compare the Action Text batch lookup, before any per-node fallbacks.
require "active_record"
require "pg"
require "globalid"
require "nokogiri"
require "action_text/deprecator"
require "action_text/attachable"
require "action_text/fragment"
require "action_text/html_conversion"
require "action_text/bottom_up_reducer"
require "action_text/plain_text_conversion"
require "action_text/attachments/minification"
require "action_text/attachments/conversion"
require "action_text/attachments/trix_conversion"
require "action_text/attachments/caching"
require "action_text/attachment"

GlobalID.app = "campfire"
SignedGlobalID.verifier = ActiveSupport::MessageVerifier.new(
  "0123456789abcdef0123456789abcdef", digest: "SHA256", serializer: :json, url_safe: true)
options = PG::Connection.conninfo_parse(ENV.fetch("INLINE_DATABASE")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))

class User < ActiveRecord::Base
  def attachable_plain_text_representation(caption) = "@#{name}"
end

class CustomEmoji < ActiveRecord::Base
  self.table_name = "custom_emojis"
  def attachable_plain_text_representation(caption) = ":#{name}:"
end

body, editor = JSON.parse(STDIN.read)
fragment = ActionText::Fragment.wrap(Nokogiri::HTML5.fragment(body))
ids = fragment.find_all("action-text-attachment").map { |node| node["sgid"] }
resolved = ActionText::Attachable.from_attachable_sgids(ids)
records = ids.map { |id| resolved[id] }
members = ActiveRecord::Base.connection.select_values("SELECT user_id FROM memberships WHERE room_id = 1")
stored = ActionText::Attachment.fragment_by_minifying_attachments(Nokogiri::HTML5.fragment(editor))
plain = stored.replace("action-text-attachment") do |node|
  label = ActionText::Attachment.from_node(node, resolved.fetch(node["sgid"])).to_plain_text
  node.replace(Nokogiri::XML::Text.new(label, node.document))
  node
end
visible = records.map { |r| r unless r.is_a?(User) && !members.include?(r.id) }
puts JSON.generate(labels: visible.map { |r| r&.attachable_plain_text_representation(nil).to_s },
  mentions: records.grep(User).uniq.map(&:id) & members, stored: stored.to_html, text: plain.to_plain_text)
