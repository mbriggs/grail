require "active_model"
require "action_text"
require "action_text/editor/trix_editor"
require "json"

editor = ActionText::Editor::TrixEditor.new
# SQLite owns identity resolution. Supply an attachable explicitly to
# bypass Rails' GlobalID lookup of the opaque Grail tokens.
def canonicalize(fragment)
  fragment.replace(ActionText::TrixAttachment::SELECTOR) do |node|
    ActionText::Attachment.from_attributes(ActionText::TrixAttachment.new(node).attributes, Object.new)
  end
end
source = canonicalize(ActionText::Fragment.wrap(STDIN.read))
if ARGV.first == "form"
  source = ActionText::AttachmentGallery.fragment_by_canonicalizing_attachment_galleries(source)
else
  groups = ActionText::AttachmentGallery.find_attachment_gallery_nodes(source)
  abort "expected two galleries with a quoted second group" unless groups.size == 2 && groups.last.parent.name == "blockquote"
  gallery = groups.first
  # Remove one occurrence and change order in the editor.
  gallery.children.first.remove
  gallery.children.last.add_next_sibling(gallery.children.first)
end
edited = editor.as_editable(source)
canonical = canonicalize(edited)
plain = canonical.replace(ActionText::Attachment.tag_name) do |node|
  attachment = ActionText::Attachment.from_node(node, Object.new)
  figure = Nokogiri::HTML5.fragment("<figure><figcaption></figcaption></figure>")
  if ARGV.first == "form"
    image = Nokogiri::XML::Node.new("img", figure.document)
    image["alt"] = node["filename"]
    figure.at_css("figcaption").add_previous_sibling(image)
  end
  figure.at_css("figcaption").content = attachment.caption || "tea.png"
  figure.to_html
end
result = [edited.to_html, plain.to_plain_text]
result << plain.to_html if ARGV.first == "form"
puts JSON.generate(result)
