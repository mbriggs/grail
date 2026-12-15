require "json"
require "base64"
require "active_support"
require "action_mailbox/mail_ext"

# InboundEmail#mail calls Mail.from_source on the retained bytes.
puts JSON.generate(JSON.parse(STDIN.read).map do |source|
  mail = Mail.from_source(Base64.strict_decode64(source))
  bodies = mail.multipart? ? [mail.text_part, mail.html_part].compact : [mail]
  (bodies + mail.attachments.to_a).map do |part|
    { kind: part.mime_type, name: part.filename.to_s, data: Base64.strict_encode64(part.body.decoded) }
  end
end)
