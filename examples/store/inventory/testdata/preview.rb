require "action_mailer"
require "action_view"
require "action_view/testing/resolvers"
require "json"
require "base64"

class StockroomMailer < ActionMailer::Base
  self.view_paths = [ActionView::FixtureResolver.new(
    "stockroom_mailer/plain_notice.text.erb" => "Tea & cake",
    "stockroom_mailer/html_notice.html.erb" => "<b>Tea &amp; cake</b>",
    "stockroom_mailer/preview.text.erb" => "<%= @name %> is back in stock.\nView product: <%= @product %>\nUnsubscribe: <%= @stop %>",
    "stockroom_mailer/preview.html.erb" => '<p><a href="<%= @product %>"><%= @name %></a> is back in stock.</p><p><a href="<%= @stop %>">Unsubscribe</a></p>'
  )]

  def plain_notice
    mail(from: "alerts@example.org", to: "reader@example.org", subject: "Tea")
  end

  def html_notice(download)
    attachments["stock.bin"] = { mime_type: "application/octet-stream", content: (0..255).to_a.pack("C*") } if download
    mail(from: "alerts@example.org", to: "reader@example.org", subject: "Tea")
  end

  def badges(download)
    attachments.inline["badge.png"] = { mime_type: "image/png", content: [0, 1, 255].pack("C*") }
    attachments["stock.bin"] = { mime_type: "application/octet-stream", content: (0..255).to_a.pack("C*") } if download
    mail(from: "alerts@example.org", to: "reader@example.org", subject: "Tea") do |format|
      format.text { render plain: "Tea" }
      format.html { render html: %(<img src="#{attachments["badge.png"].url}">).html_safe }
    end
  end

  def preview(with_files)
    if with_files
      attachments["stock.bin"] = { mime_type: "application/octet-stream", content: (0..255).to_a.pack("C*") }
      attachments["empty.bin"] = { mime_type: "application/octet-stream", content: "" }
      attachments["résumé + 茶.csv"] = { mime_type: "text/csv", content: "Tea,3\r\n" }
      attachments["meeting.ics"] = { mime_type: "text/calendar; method=REQUEST", content: "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n" }
    end
    @name = "Tea & coffee"
    @product = "https://store.example.org/products/1"
    @stop = "https://store.example.org/unsubscribe/preview"
    mail(from: email_address_with_name("alerts@example.org", "Tea, Inc."),
         to: email_address_with_name("reader@example.org", "Renée"),
         reply_to: email_address_with_name("returns@example.org", "Returns"), subject: "#{@name} is back in stock")
  end
end

def tree(part, image_url = nil)
  if part.multipart?
    [part.mime_type, part.parts.map { |child| tree(child, image_url) }]
  elsif part.attachment?
    data = part.decoded.b
    data = data.gsub("\r\n", "\n") if part.mime_type == "text/calendar"
    [part.mime_type, part.filename, part.inline?, part.content_type_parameters["method"], data]
  else
    text = part.decoded.gsub("\r\n", "\n")
    text = text.sub(image_url, "cid:badge") if image_url && part.mime_type == "text/html"
    [part.mime_type, text]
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
plain, mixed, literal, *badges = JSON.parse(STDIN.read).map { |wire| Base64.strict_decode64(wire) }
[plain, mixed].each_with_index do |wire, i|
  actual = inspect_message(wire)
  expected = inspect_message(StockroomMailer.preview(i == 1).encoded)
  abort "Grail #{actual.inspect} Rails #{expected.inspect}" unless actual == expected
  if i == 1
    files = Mail.read_from_string(wire).attachments
    names = files.map(&:filename)
    # Mail normalizes calendar text in its own writer. Check Grail's
    # exact bytes as well as the comparison after newline normalization.
    calendar = files["meeting.ics"]
    abort "changed method" unless calendar.content_type_parameters["method"] == "REQUEST"
    abort "changed calendar bytes" unless calendar.decoded.b == "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n"
    abort "changed attachment names: #{names.inspect}" unless names == ["stock.bin", "empty.bin", "résumé + 茶.csv", "meeting.ics"]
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

# Resolve each reference before normalizing the independently generated IDs.
def badge_tree(wire)
  message = Mail.read_from_string(wire)
  image = message.attachments["badge.png"]
  abort "missing inline ID" unless image.inline? && image.content_id.present?
  html = message.html_part.decoded
  abort "unresolved inline reference" unless html == %(<img src="#{image.url}">)
  tree(message, image.url)
end

notices = badges.pop(3)
[StockroomMailer.plain_notice, StockroomMailer.html_notice(false), StockroomMailer.html_notice(true)].each_with_index do |notice, index|
  expected = tree(Mail.read_from_string(notice.encoded))
  actual = tree(Mail.read_from_string(notices.fetch(index)))
  abort "Grail #{actual.inspect} Rails #{expected.inspect}" unless actual == expected
end

# Rails groups the entire alternative with inline images. Grail limits
# the related part to HTML. Require both trees exactly, including any
# outer download, while comparing the same decoded leaves.
def grail_badge_tree(rails)
  case rails
  in ["multipart/mixed", [body, file]]
    ["multipart/mixed", [grail_badge_tree(body), file]]
  in ["multipart/related", [["multipart/alternative", [text, html]], image]]
    ["multipart/alternative", [text, ["multipart/related", [html, image]]]]
  else
    abort "unexpected Rails badge structure: #{rails.inspect}"
  end
end

abort "missing inline examples" unless badges.size == 2
badges.each_with_index do |wire, index|
  actual = badge_tree(wire)
  expected = grail_badge_tree(badge_tree(StockroomMailer.badges(index == 1).encoded))
  abort "Grail #{actual.inspect} Rails #{expected.inspect}" unless actual == expected
end
