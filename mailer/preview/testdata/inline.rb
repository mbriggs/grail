require "action_mailer"
require "action_mailer/inline_preview_interceptor"
require "mail"
require "json"
require "base64"

html, pixel = JSON.parse(STDIN.read)
message = Mail.new
message.attachments.inline["pixel.png"] = {
  mime_type: "image/png", content: Base64.strict_decode64(pixel), content_id: "<pixel@desk.test>"
}
message.html_part = Mail::Part.new do
  content_type "text/html"
  body html
end
print ActionMailer::InlinePreviewInterceptor.previewing_email(message).html_part.decoded
