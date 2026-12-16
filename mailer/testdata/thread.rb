require "action_mailer"
require "json"

class DeskMailer < ActionMailer::Base
  def ticket(raw)
    reply = Mail.read_from_string(raw).reply
    headers["In-Reply-To"] = reply["In-Reply-To"].decoded if reply.in_reply_to
    headers["References"] = reply["References"].decoded if reply.references
    mail(from: "desk@example.org", to: "owner@example.org", subject: "Re: ticket", body: "Fixed")
  end
end

puts JSON.generate(JSON.parse(STDIN.read).map do |raw|
  wire = Mail.read_from_string(DeskMailer.ticket(raw).message.encoded)
  [wire.in_reply_to, *Array(wire.references)]
end)
