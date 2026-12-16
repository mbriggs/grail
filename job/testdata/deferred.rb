require_relative "solid_queue_adapter"
ActiveJob::Base.include ActiveJob::EnqueueAfterTransactionCommit

class Label < ActiveJob::Base
  include ActiveJob::BatchId
  self.queue_adapter = ActiveJob::QueueAdapters::SolidQueueAdapter.new
  self.logger = nil
  self.enqueue_after_transaction_commit = false
  def concurrency_key = nil

  before_enqueue do |job|
    puts "hook #{job.priority}"
    raise "offline" if job.priority == 9
  end
end

class DeferredLabel < Label
  self.enqueue_after_transaction_commit = true
end

def rows(stage)
  puts "#{stage} [#{SolidQueue::Job.order(:id).pluck(:priority).join(",")}]"
end

def submit(priority)
  DeferredLabel.new.retry_job(wait_until: Time.at(2_200_000_000), queue: "reprints", priority: priority)
end

ActiveRecord::Base.transaction do
  ActiveRecord::Base.transaction(requires_new: true) { submit(7) }
  raise ActiveRecord::Rollback
end
rows("rollback")

ActiveRecord::Base.transaction do
  ActiveRecord::Base.transaction(requires_new: true) do
    submit(8)
    raise ActiveRecord::Rollback
  end
  ActiveJob.perform_all_later(DeferredLabel.new.set(priority: 3), Label.new.set(priority: 1),
    DeferredLabel.new.set(priority: 4), Label.new.set(priority: 2))
  ActiveRecord::Base.transaction(requires_new: true) { submit(5) }
  rows("inside")
end
rows("commit")
job = SolidQueue::Job.last
puts "#{job.queue_name} #{job.scheduled_at.to_i}"

begin
  ActiveRecord::Base.transaction do
    ActiveJob.perform_all_later(Label.new.set(priority: 6))
    submit(9)
  end
  raise "expected failure"
rescue RuntimeError => e
  raise unless e.message == "offline"
end
rows("failure")
