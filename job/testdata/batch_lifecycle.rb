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
  failed ? last.failed_with(RuntimeError.new("offline")) : last.destroy!
  batch.reload
  raise unless batch.finished? && batch.failed? == failed && batch.total_jobs == 2
  raise unless batch.failed_jobs == (failed ? 1 : 0) && batch.completed_jobs == (failed ? 1 : 2)
  callbacks = SolidQueue::Job.where(class_name: "ReportCallback").order(:id)
  raise unless callbacks.map { |j| j.arguments.fetch("arguments").sole } == [failed ? "failure" : "success", "finish"]
  raise unless callbacks.all? { |j| j.batch_id.nil? && j.arguments.fetch("callback_batch_id") == batch.id }
  SolidQueue::Job.delete_all
  batch.destroy!
end
