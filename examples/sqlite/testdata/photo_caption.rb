require "action_text"
require "json"

# Exercise the editor attribute split and reassembly without a full Rails app.
# Feed the resulting caption through Action Text's ordinary figure conversion.
puts JSON.generate(JSON.parse(STDIN.read).map do |filename, caption|
  figure = ActionText::TrixAttachment.from_attributes("filename" => filename, "caption" => caption)
  attributes = ActionText::TrixAttachment.new(Nokogiri::HTML5.fragment(figure.to_html).children.first).attributes
  node = ActionText::HtmlConversion.create_element("action-text-attachment", attributes)
  attachment = ActionText::Attachment.from_node(node, Object.new)
  html = Nokogiri::HTML5.fragment("<figure><figcaption></figcaption></figure>")
  html.at_css("figcaption").content = attachment.caption || attributes.fetch("filename")
  ActionText::Fragment.wrap(html).to_plain_text
end)
