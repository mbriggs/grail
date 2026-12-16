require_relative "solid_queue_setup"
require "active_job"
require "active_job/batch_id"
require "rails/version"
def SolidQueue.on_worker_stop(&block) = nil
require "active_job/queue_adapters/solid_queue_adapter"

ActiveRecord::Migration.verbose = false
load File.join(ENV.fetch("GRAIL_SOLID_QUEUE_ROOT"), "lib/generators/solid_queue/install/templates/db/queue_schema.rb")
