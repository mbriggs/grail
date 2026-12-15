require "action_mailer"
require "json"
require "base64"

class StockroomMailer < ActionMailer::Base
  def preview(with_files)
    if with_files
      attachments["stock.bin"] = { mime_type: "application/octet-stream", content: (0..255).to_a.pack("C*") }
      attachments["empty.bin"] = { mime_type: "application/octet-stream", content: "" }
      attachments["résumé + 茶.csv"] = { mime_type: "text/csv", content: "Tea,3\r\n" }
    end
    mail(from: "alerts@example.org", to: "reader@example.org", subject: "Tea & coffee is back in stock") do |format|
      format.text { render plain: "View product: https://store.example.org/products/1\nUnsubscribe: https://store.example.org/unsubscribe/preview" }
      format.html do
        render html: %q{<p><a href="https://store.example.org/products/1">Tea &amp; coffee</a> is back in stock.</p><p><a href="https://store.example.org/unsubscribe/preview">Unsubscribe</a></p>}.html_safe
      end
    end
  end
end

def tree(part)
  if part.multipart?
    [part.mime_type, part.parts.map { |child| tree(child) }]
  elsif part.attachment?
    [part.mime_type, part.filename, part.decoded.b]
  else
    [part.mime_type, part.decoded.gsub("\r\n", "\n")]
  end
end

def inspect_message(wire)
  message = Mail.read_from_string(wire)
  [message.from, message.to, message.subject, tree(message)]
end

# Decode both wires through Mail so randomly chosen boundaries, dates,
# message IDs and transfer encodings do not affect the comparison.
plain, mixed, literal = JSON.parse(STDIN.read).map { |wire| Base64.strict_decode64(wire) }
[plain, mixed].each_with_index do |wire, i|
  actual = inspect_message(wire)
  expected = inspect_message(StockroomMailer.preview(i == 1).encoded)
  abort "Grail #{actual.inspect} Rails #{expected.inspect}" unless actual == expected
  if i == 1
    names = Mail.read_from_string(wire).attachments.map(&:filename)
    abort "changed attachment names: #{names.inspect}" unless names == ["stock.bin", "empty.bin", "résumé + 茶.csv"]
  end
end

# The application supplied text that happens to look like an encoded word.
# Compare against the original string because Mail accepts pre-encoded headers.
subject = Mail.read_from_string(literal).subject
abort "changed literal subject: #{subject.inspect}" unless subject == "=?UTF-8?B?VGVh?= is back in stock"
