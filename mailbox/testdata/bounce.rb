require_relative "receipts"
require "action_mailer"

ActionMailbox.incinerate = false
ActionMailer::Base.delivery_method = :test
class ActionMailbox::InboundEmail
  def source = raw_email
end

class BounceMailer < ActionMailer::Base
  def rejected
    mail(from: "desk@example.org", to: "owner@example.org",
         subject: "Your email was not delivered", body: "Ticket closed")
  end
end

class ClosedMailbox < ActionMailbox::Base
  def process
    bounce_with BounceMailer.rejected
  end
end

receipt = ActionMailbox::InboundEmail.create_and_extract_message_id!(STDIN.read)
jobs = ActiveJob::Base.queue_adapter.enqueued_jobs
jobs.clear
ClosedMailbox.receive(receipt)
abort "expected deferred mail" unless ActionMailer::Base.deliveries.empty? &&
  jobs.map { |j| j[:job] } == [ActionMailer::MailDeliveryJob]
ActiveJob::Base.execute(jobs.first)
puts JSON.generate(status: receipt.reload.status, replies: ActionMailer::Base.deliveries.map { |m| [m.to.first, m.subject] })
