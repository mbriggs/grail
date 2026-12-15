require "action_controller"
require "action_mailbox"
require "active_record"
require "active_job"
require "pg"
require "base64"
require "json"

options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
ActiveRecord::Base.connection.execute(<<~SQL)
  CREATE TEMP TABLE receipts (
    id bigserial PRIMARY KEY, message_id text NOT NULL, message_checksum text NOT NULL,
    status integer NOT NULL DEFAULT 0, updated_at timestamptz,
    raw_email bytea NOT NULL, UNIQUE(message_id, message_checksum)
  )
SQL
GlobalID.app = "grail"
ActiveJob::Base.queue_adapter = :test
ActiveJob::Base.logger = nil
ActionMailbox.ingress = :relay
ActiveRecord::Base.logger = Logger.new(IO::NULL)

# Keep the upstream identity and enqueue callbacks. The probe stores
# bytes on the same row instead of configuring an Active Storage service.
require "action_mailbox/record"
module ActionMailbox
  class InboundEmail < Record
    self.table_name = "receipts"
    require "action_mailbox/inbound_email/message_id"
    require "action_mailbox/inbound_email/routable"
    require "action_mailbox/inbound_email/incineratable"
    require "action_mailbox/inbound_email/incineratable/incineration"
    include GlobalID::Identification
    def self.has_one_attached(*) = nil
    def self.create_and_upload_raw_email!(source) = source
  end
end

require "action_mailbox/inbound_email"
require "action_mailbox/incineration_job"
require "action_mailbox/routing_job"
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
sources = receipts.map { |row| Base64.strict_encode64(row.raw_email) }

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
