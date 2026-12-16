# Each invocation connects to a single fresh test database.
require "active_record"
require "active_support/core_ext/string/starts_ends_with"
require "zeitwerk"
require "pg"
require "solid_queue/processes/unrecoverable_error"
require "solid_queue/processes/process_pruned_error"

module SolidQueue
  def self.table_name_prefix = "solid_queue_"
  def self.connects_to = nil
  def self.use_skip_locked = true
  def self.process_alive_threshold = 1.minute
  def self.instrument(event, **payload, &block)
    ActiveSupport::Notifications.instrument("#{event}.solid_queue", **payload, &block)
  end
end

root = ENV.fetch("GRAIL_SOLID_QUEUE_ROOT")
loader = Zeitwerk::Loader.new
loader.push_dir(File.join(root, "app/models"))
loader.push_dir(File.join(root, "app/jobs"))
loader.setup
options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
