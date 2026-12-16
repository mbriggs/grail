require_relative "receipts"
require "action_mailbox/base_controller"
module ActionMailbox::Ingresses
  module Relay; end
end
require "action_mailbox/ingresses/relay/inbound_emails_controller"
controller = ActionMailbox::Ingresses::Relay::InboundEmailsController
controller.define_method(:password) { "secret" }
relay = controller.action(:create)
statuses = JSON.parse(STDIN.read).map do |auth, type, body|
  env = Rack::MockRequest.env_for("https://example.org/", method: "POST", input: Base64.strict_decode64(body),
    "HTTP_AUTHORIZATION" => auth, "CONTENT_TYPE" => type)
  status, _, response = relay.call(env)
  response.close if response.respond_to?(:close)
  status
end
receipts = ActionMailbox::InboundEmail.order(:id).to_a
jobs = ActiveJob::Base.queue_adapter.enqueued_jobs
abort "unexpected routing job" unless jobs.all? { |job| job[:job] == ActionMailbox::RoutingJob }
targets = jobs.map { |job| job[:args].first.fetch("_aj_globalid") }
abort "wrong routing targets" unless targets == receipts.map { |row| row.to_global_id.to_s }
# Let InboundEmail#source read the bytea fixture through its download API.
receipts.each do |row|
  blob = row.raw_email
  blob.define_singleton_method(:download) { self }
  row.define_singleton_method(:raw_email) { blob }
end
sources = receipts.map { |row| Base64.strict_encode64(row.source) }

require "active_support/testing/time_helpers"
include ActiveSupport::Testing::TimeHelpers
Time.zone = "UTC"
travel_to Time.utc(2026, 1, 1, 12)
jobs.clear
delivered, bounced, failed, disabled = receipts
delivered.delivered!
bounced.bounced!
failed.failed!
ActionMailbox.incinerate = false
disabled.delivered!
expected = [delivered, bounced, failed].map { |row| row.to_global_id.to_s }
abort "wrong incineration targets" unless jobs.map { |job| job[:args].first.fetch("_aj_globalid") } == expected
abort "wrong schedule" unless jobs.all? { |job|
  job[:job] == ActionMailbox::IncinerationJob && job[:at] == 30.days.from_now.to_f
}
sweep = ->(row) { ActionMailbox::IncinerationJob.perform_now(row.reload) }
sweep.call(delivered)
abort "early deletion" if delivered.destroyed?
ActionMailbox.incinerate = true
disabled.failed!
disabled.pending!
# Execution checks the cutoff at end of day. A job invoked manually
# on the scheduled date can delete before the exact scheduled instant.
travel_to Time.utc(2026, 1, 31, 1)
sweep.call(delivered)
abort "expected date-level eligibility" unless delivered.destroyed?
travel_to Time.utc(2026, 1, 31, 12)
[bounced, failed, disabled].each(&sweep)
abort "wrong retained receipts" unless bounced.destroyed? && failed.destroyed? && !disabled.destroyed?
puts JSON.generate(statuses: statuses, sources: sources)
