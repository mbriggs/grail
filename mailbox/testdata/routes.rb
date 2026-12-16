require "json"
require "active_support"
require "active_support/core_ext/string/inflections"
require "action_mailbox/mail_ext"
require "action_mailbox/router"

class TicketsMailbox; end
class HelpMailbox; end

router = ActionMailbox::Router.new
router.add_routes("tickets@example.org" => :tickets, "help@example.org" => :help)
receipt = Struct.new(:mail)
results = JSON.parse(STDIN.read).map do |headers|
  email = receipt.new(Mail.read_from_string(headers + "\r\n\r\nreply"))
  route = router.mailbox_for(email)&.name&.delete_suffix("Mailbox")&.downcase || "bounced"
  {route: route, addresses: email.mail.recipients_addresses.map(&:address)}
end
puts JSON.generate(results)
