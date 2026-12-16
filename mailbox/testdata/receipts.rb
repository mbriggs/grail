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
