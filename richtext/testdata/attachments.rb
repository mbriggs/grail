require "active_record"
require "active_support/message_verifier"
require "pg"
require "globalid"
require "action_text"
require "action_text/editor/trix_editor"

ActiveSupport::Messages::Metadata.use_message_serializer_for_metadata = true
GlobalID.app = "notes"
SignedGlobalID.verifier = ActiveSupport::MessageVerifier.new(
  "0123456789abcdef0123456789abcdef", digest: "SHA256", serializer: :json, url_safe: true)
options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))

class Person < ActiveRecord::Base
  include GlobalID::Identification
  include ActionText::Attachable

  def attachable_plain_text_representation(caption) = "@#{name}"
end

class Emoji < ActiveRecord::Base
  include GlobalID::Identification
  include ActionText::Attachable

  def attachable_plain_text_representation(caption) = ":#{name}:"
end

ActiveRecord::Base.connection.execute("CREATE TEMP TABLE people(id bigint PRIMARY KEY, name text);
  INSERT INTO people VALUES (1,'Ada <&>');
  CREATE TEMP TABLE emojis(id bigint PRIMARY KEY, name text);
  INSERT INTO emojis VALUES (1,'wave')")
ada = STDIN.read
wave = Emoji.find(1).attachable_sgid
missing = Person.new(id: 99).attachable_sgid
other = Person.find(1).to_sgid(for: "other", expires_in: nil).to_s
records = ActionText::Attachable.from_attachable_sgids([ada, missing, wave, ada, other])
raise "unexpected batch lookup" unless records == { ada => Person.find(1), wave => Emoji.find(1) }

slots = [ada, wave, ada].map { |id| %(<action-text-attachment sgid="#{id}"></action-text-attachment>) }
stored = ActionText::Fragment.wrap(Nokogiri::HTML5.fragment("<blockquote>#{slots.join(" ")}</blockquote>"))
trix = ActionText::Editor::TrixEditor.new
editable = trix.as_editable(stored)
plain = stored.replace("action-text-attachment") do |node|
  text = ActionText::Attachment.from_node(node, records.fetch(node["sgid"])).to_plain_text
  node.replace(Nokogiri::XML::Text.new(text, node.document))
  node
end
puts JSON.generate(trix: editable.to_html, canonical: trix.as_canonical(editable).to_html,
  text: plain.to_plain_text, missing: missing, other: other)
