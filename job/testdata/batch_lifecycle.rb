# Exercise the upstream callbacks with actual Active Job serialization.
require "active_job"
require "active_job/batch_id"

class ReportCallback < ActiveJob::Base
  include ActiveJob::BatchId
  def concurrency_key = nil
end

[false, true].each do |failed|
  batch = SolidQueue::Batch.enqueue(
    on_success: ReportCallback.new("success"), on_failure: ReportCallback.new("failure"),
    on_finish: ReportCallback.new("finish")
  ) do |b|
    2.times do
      SolidQueue::Job.create!(batch_id: b.id, active_job_id: SecureRandom.uuid,
        queue_name: "reports", class_name: "Label", arguments: {}, scheduled_at: Time.current)
    end
  end
  raise unless batch.pending_jobs == 2
  first, last = batch.jobs.order(:id)
  first.destroy!
  raise unless batch.reload.pending_jobs == 1 && batch.completed_jobs == 1
  finishes = []
  capture = ->(event) { finishes << event.payload }
  ActiveSupport::Notifications.subscribed(capture, "finish_batch.solid_queue") do
    failed ? last.failed_with(RuntimeError.new("offline")) : last.destroy!
  end
  batch.reload
  raise unless batch.finished? && batch.failed? == failed && batch.total_jobs == 2
  raise unless batch.failed_jobs == (failed ? 1 : 0) && batch.completed_jobs == (failed ? 1 : 2)
  payload = finishes.sole
  raise unless payload[:batch_id] == batch.id && payload[:total_jobs] == 2
  raise unless payload[:failed_jobs] == batch.failed_jobs && payload[:completed_jobs] == batch.completed_jobs
  callbacks = SolidQueue::Job.where(class_name: "ReportCallback").order(:id)
  raise unless callbacks.map { |j| j.arguments.fetch("arguments").sole } == [failed ? "failure" : "success", "finish"]
  raise unless callbacks.all? { |j| j.batch_id.nil? && j.arguments.fetch("callback_batch_id") == batch.id }
  SolidQueue::Job.delete_all
  batch.destroy!
end

# Bulk deletion bypasses after_commit. Compare recovery and the next idle pass.
batch = SolidQueue::Batch.enqueue do |b|
  3.times do
    SolidQueue::Job.create!(batch_id: b.id, active_job_id: SecureRandom.uuid,
      queue_name: "reports", class_name: "Label", arguments: {}, scheduled_at: Time.current)
  end
end
SolidQueue::ReadyExecution.discard_all_in_batches
raise if batch.reload.finished?
batch.update_columns(enqueued_at: 5.seconds.ago)
sweeps = []
capture = ->(event) { sweeps << event.payload.fetch(:finished_batches) }
ActiveSupport::Notifications.subscribed(capture, "sweep_stalled_batches.solid_queue") do
  2.times { SolidQueue::Batch.sweep_stalled }
end
raise unless sweeps == [1, 0] && batch.reload.finished? && batch.completed_jobs == 3
batch.destroy!

class LabelCallback < ReportCallback
  before_enqueue { self.priority = -3 }
end

class SkipLabel < LabelCallback
  before_enqueue { throw :abort }
end

class FinishLabel < LabelCallback
  class_attribute :reject_finish, default: false
  after_enqueue { raise "offline" if reject_finish }
end

[true, false].each do |veto|
  FinishLabel.reject_finish = !veto
  batch = SolidQueue::Batch.enqueue(
    on_success: veto ? SkipLabel.new("skip") : LabelCallback.new("success"),
    on_finish: FinishLabel.new("finish")
  ) do |b|
    SolidQueue::Job.create!(batch_id: b.id, active_job_id: SecureRandom.uuid,
      queue_name: "reports", class_name: "Label", arguments: {}, scheduled_at: Time.current)
  end
  batch.jobs.sole.destroy!
  unless veto
    raise if batch.reload.finished? || SolidQueue::Job.exists?
    raise unless batch.pending_jobs == 0
    FinishLabel.reject_finish = false
    batch.finish
  end
  raise unless batch.reload.finished?
  jobs = SolidQueue::Job.order(:id).to_a
  expected = veto ? ["finish"] : ["success", "finish"]
  raise unless jobs.map { |j| j.arguments.fetch("arguments").sole } == expected
  raise unless jobs.all? { |j| j.batch_id.nil? && j.priority == -3 }
  SolidQueue::Job.delete_all
  batch.destroy!
end
