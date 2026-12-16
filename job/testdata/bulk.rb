require_relative "solid_queue_setup"
require "active_job"
require "active_job/batch_id"
require "rails/version"
def SolidQueue.on_worker_stop(&block) = nil
require "active_job/queue_adapters/solid_queue_adapter"

ActiveRecord::Migration.verbose = false
load File.join(ENV.fetch("GRAIL_SOLID_QUEUE_ROOT"), "lib/generators/solid_queue/install/templates/db/queue_schema.rb")
class BulkLabel < ActiveJob::Base
  include ActiveJob::BatchId
  self.queue_adapter = ActiveJob::QueueAdapters::SolidQueueAdapter.new
  self.logger = nil
  before_enqueue { raise "individual enqueue" }
  def concurrency_key = arguments.last
  def self.concurrency_limit = 1
  def self.concurrency_duration = 3.minutes
  def self.concurrency_on_conflict = :block
end

class RedundantLabel < BulkLabel
  def self.concurrency_on_conflict = :discard
end

jobs = [nil, "a", "b", nil, "b", "a"].each_with_index.map do |key, i|
  (i == 5 ? RedundantLabel : BulkLabel).new(i, key).set(priority: i, queue: "labels")
end
jobs[3].set(wait: 1.hour)
batch = SolidQueue::Batch.enqueue { ActiveJob.perform_all_later(jobs) }
raise unless [batch.reload.total_jobs, batch.pending_jobs, batch.completed_jobs] == [6, 5, 1]
raise unless batch.jobs.pluck(:id).sort == jobs.filter_map(&:provider_job_id).sort
puts [SolidQueue::ReadyExecution.count, SolidQueue::BlockedExecution.count,
  SolidQueue::ScheduledExecution.count, jobs.select(&:successfully_enqueued?).map(&:priority).join(",")].join(" ")
