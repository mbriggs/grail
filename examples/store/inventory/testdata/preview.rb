require "action_mailer"
require "action_view"
require "action_view/testing/resolvers"
require "json"
require "base64"

class StockroomMailer < ActionMailer::Base
  self.view_paths = [ActionView::FixtureResolver.new(
    "stockroom_mailer/preview.text.erb" => "<%= @name %> is back in stock.\nView product: <%= @product %>\nUnsubscribe: <%= @stop %>",
    "stockroom_mailer/preview.html.erb" => '<p><a href="<%= @product %>"><%= @name %></a> is back in stock.</p><p><a href="<%= @stop %>">Unsubscribe</a></p>'
  )]

  def preview(with_files)
    if with_files
      attachments["stock.bin"] = { mime_type: "application/octet-stream", content: (0..255).to_a.pack("C*") }
      attachments["empty.bin"] = { mime_type: "application/octet-stream", content: "" }
      attachments["résumé + 茶.csv"] = { mime_type: "text/csv", content: "Tea,3\r\n" }
    end
    @name = "Tea & coffee"
    @product = "https://store.example.org/products/1"
    @stop = "https://store.example.org/unsubscribe/preview"
    mail(from: email_address_with_name("alerts@example.org", "Tea, Inc."),
         to: email_address_with_name("reader@example.org", "Renée"),
         reply_to: email_address_with_name("returns@example.org", "Returns"), subject: "#{@name} is back in stock")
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
  addresses = %i[from to reply_to].map do |field|
    message[field].addrs.map { |a| [a.address, a.display_name] }
  end
  [addresses, message.subject, tree(message)]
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
decoded = Mail.read_from_string(literal)
file = decoded.attachments.fetch(0)
abort "changed quoted filename: #{file.filename.inspect}" unless file.filename == 'Tea "large" + 50%.bin'
abort "changed file bytes" unless file.decoded.b == (0..255).to_a.pack("C*")
subject = decoded.subject
abort "changed literal subject: #{subject.inspect}" unless subject == "=?UTF-8?B?VGVh?= is back in stock"

# Changing the mailer's transport leaves composition alone. Neither
# rendering a preview nor delivering through a custom method adds test mail.
class Provider
  def initialize(settings)
    @outbox = settings.fetch(:outbox)
  end

  def deliver!(message)
    @outbox << message.encoded
  end
end

outbox = []
StockroomMailer.add_delivery_method :provider, Provider, outbox: outbox
StockroomMailer.delivery_method = :test
StockroomMailer.preview(false).deliver_now
captured = StockroomMailer.deliveries.fetch(0)
StockroomMailer.delivery_method = :provider
StockroomMailer.preview(false).encoded
abort "preview sent mail" unless outbox.empty?
StockroomMailer.preview(false).deliver_now
abort "delivery method leaked" unless StockroomMailer.deliveries.size == 1 && outbox.size == 1
abort "delivery changed content" unless inspect_message(captured.encoded) == inspect_message(outbox.first)
