require "action_mailer"

class DeskMailer < ActionMailer::Base
  self.delivery_method = :smtp
  self.raise_delivery_errors = true

  def ticket
    mail(from: "desk@example.org", to: ["owner@example.org", "jo@example.org"],
         cc: ["team@example.org", "help@example.org"],
         bcc: ["archive@example.org", "secret@example.org"],
         message_id: "<ticket-74@example.org>", subject: "Re: ticket 74",
         body: "Fixed\n.\n.still here")
  end
end

DeskMailer.smtp_settings = {address: "127.0.0.1", port: Integer(ARGV.fetch(0)),
                            domain: "localhost", enable_starttls_auto: false,
                            open_timeout: 3, read_timeout: 3}
begin
  DeskMailer.ticket.deliver_now
  puts "accepted"
rescue Net::SMTPError, EOFError, IOError, SystemCallError => error
  puts error.class.name
end
