require_relative "solid_queue_setup"

if ARGV.fetch(0) == "claim"
  ActiveRecord::Migration.verbose = false
  load File.join(ENV.fetch("GRAIL_SOLID_QUEUE_ROOT"), "lib/generators/solid_queue/install/templates/db/queue_schema.rb")
  require_relative "batch_lifecycle"
  worker = SolidQueue::Process.register(kind: "Worker", pid: Process.pid, name: "delivery")
  # Lose a registration inside perform. After pruning admits B, the
  # return of A must not also admit C. See claimed_execution_test.rb.
  class PrunedLabel < ActiveJob::Base
    def self.concurrency_limit = 1
    def self.concurrency_duration = 3.minutes
    def self.concurrency_on_conflict = :block
    def perform
      owner = SolidQueue::Process.find_by!(name: "stale")
      owner.update!(last_heartbeat_at: 1.hour.ago)
      SolidQueue::Process.prune
      raise unless SolidQueue::FailedExecution.sole.job_id == provider_job_id
      raise unless SolidQueue::ReadyExecution.count == 1 && SolidQueue::BlockedExecution.count == 1
    end
  end
  stale = SolidQueue::Process.register(kind: "Worker", pid: Process.pid, name: "stale")
  labels = 3.times.map do
    SolidQueue::Job.create!(queue_name: "stale", class_name: "PrunedLabel", priority: 0,
      concurrency_key: "single", arguments: PrunedLabel.new.serialize, scheduled_at: Time.current)
  end
  claim = SolidQueue::ReadyExecution.claim(["stale"], 1, stale.id).sole
  raise unless claim.job_id == labels.first.id && SolidQueue::BlockedExecution.count == 2
  claim.perform
  raise unless SolidQueue::Process.sole.id == worker.id
  raise unless labels[0].reload.failed? && labels[1].reload.ready? && labels[2].reload.blocked?
  raise unless SolidQueue::Semaphore.find_by!(key: "single").value == 0
  labels.each { |label| label.reload.destroy! }

  # Two attempts to record one occurrence must leave exactly one job.
  class DailyLabel < ReportCallback
    def self.queue_adapter_name = "solid_queue"
    class_attribute :mode, :calls, default: 0
    before_enqueue do
      self.class.calls += 1
      throw :abort if mode == :veto
      self.priority = -5
    end
    after_enqueue { raise "printer offline" if mode == :fail }

  end
  instant = Time.utc(2025, 1, 1, 9)
  task = SolidQueue::RecurringTask.from_configuration("daily", class: "DailyLabel", schedule: "every day at 9am")
  DailyLabel.mode = :veto
  task.enqueue(at: instant)
  raise if SolidQueue::Job.exists? || SolidQueue::RecurringExecution.exists?
  DailyLabel.mode = :fail
  begin
    task.enqueue(at: instant)
    raise "missing callback failure"
  rescue RuntimeError => e
    raise unless e.message == "printer offline"
  end
  raise if SolidQueue::Job.exists? || SolidQueue::RecurringExecution.exists?
  DailyLabel.mode = :ok
  occurrences = []
  capture = ->(event) { occurrences << event.payload }
  ActiveSupport::Notifications.subscribed(capture, "enqueue_recurring_task.solid_queue") do
    raise unless task.enqueue(at: instant)
    raise if task.enqueue(at: instant)
  end
  # The duplicate runs callbacks before the unique occurrence insert rolls back.
  raise unless DailyLabel.calls == 4 && SolidQueue::Job.sole.priority == -5
  raise unless occurrences.size == 2 && occurrences.all? { |p| p[:task] == "daily" && p[:at] == instant }
  raise unless occurrences.first[:active_job_id] == SolidQueue::Job.sole.active_job_id
  raise unless occurrences.last[:skipped] && !occurrences.last[:active_job_id]
  SolidQueue::RecurringExecution.clear_in_batches
  raise unless SolidQueue::RecurringExecution.sole.job_id == SolidQueue::Job.sole.id
  SolidQueue::Job.sole.destroy!
  SolidQueue::RecurringExecution.clear_in_batches
  raise if SolidQueue::RecurringExecution.exists?
  # A shared key blocks across queues. Clearing its holder admits the
  # highest-priority waiter, even if it belongs to the queue being cleared.
  class LimitedLabel
    def self.concurrency_limit = 1
    def self.concurrency_duration = 3.minutes
    def self.concurrency_on_conflict = :block
  end
  class RedundantLabel < LimitedLabel
    def self.concurrency_on_conflict = :discard
  end
  create = ->(name, priority, klass = LimitedLabel) {
    SolidQueue::Job.create!(queue_name: name, class_name: klass.name, priority: priority,
      concurrency_key: "printer", arguments: {}, scheduled_at: Time.current)
  }
  holder = create.call("print", 0)
  cross = create.call("check", 0)
  urgent = create.call("print", -1)
  raise unless create.call("check", -10, RedundantLabel).destroyed?
  raise unless holder.ready? && cross.blocked? && urgent.blocked?
  automatic = []
  capture = ->(event) { automatic << event.payload.fetch(:job_id) if event.payload[:released] }
  ActiveSupport::Notifications.subscribed(capture, "release_blocked.solid_queue") do
    SolidQueue::Queue.find_by_name("print").clear
    raise unless urgent.reload.ready? && cross.reload.blocked?
    urgent.destroy!
    raise unless cross.reload.ready?
  end
  raise unless automatic == [urgent.id, cross.id]
  cross.destroy!
  # Page by due time and priority. Solid Queue acquires the shared
  # semaphore by job ID within the page. Grail admits by priority.
  scheduled = [0, -1, -2, -3].map do |priority|
    SolidQueue::Job.create!(queue_name: "print", class_name: "LimitedLabel", priority: priority,
      concurrency_key: "printer", arguments: {}, scheduled_at: 1.hour.from_now)
  end
  due = SolidQueue::ScheduledExecution.where(job_id: scheduled.first(3).map(&:id))
  due.update_all(scheduled_at: 1.minute.ago)
  dispatches = []
  capture = ->(event) { dispatches << [event.payload[:batch_size], event.payload[:size]] }
  ActiveSupport::Notifications.subscribed(capture, "dispatch_scheduled.solid_queue") do
    raise unless SolidQueue::ScheduledExecution.dispatch_next_batch(2) == 2
    raise unless scheduled[0].reload.scheduled? && scheduled[1].reload.ready? && scheduled[2].reload.blocked?
    raise unless SolidQueue::ScheduledExecution.dispatch_next_batch(2) == 1
    raise unless SolidQueue::ScheduledExecution.dispatch_next_batch(2) == 0
  end
  raise unless dispatches == [[2, 2], [2, 1]]
  raise unless scheduled[3].reload.scheduled?
  SolidQueue::BlockedExecution.update_all(expires_at: 1.minute.ago)
  releases = []
  capture = ->(event) { releases << event.payload }
  ActiveSupport::Notifications.subscribed(capture, /release(_many)?_blocked\.solid_queue/) do
    raise unless SolidQueue::BlockedExecution.unblock(1) == 0
    SolidQueue::Semaphore.where(key: "printer").delete_all
    raise unless SolidQueue::BlockedExecution.unblock(1) == 1
  end
  raise unless releases.size == 3 && releases.first[:size] == 0 && releases.last[:size] == 1
  raise unless releases[1][:released] && releases[1][:job_id] == scheduled[2].id
  raise unless scheduled[2].reload.ready? && scheduled[0].reload.blocked?
  scheduled.each { |row| row.reload.destroy! }
  # The same signed priorities and ties as the SQLite worker trace.
  ordered = [2147483647, -2, 0, -2, -2147483648, 0].map do |priority|
    SolidQueue::Job.create!(queue_name: "labels", class_name: "Label", priority: priority,
      arguments: {}, scheduled_at: Time.current)
  end
  [5, 2, 4, 3, 6, 1].each do |offset|
    events = []
    capture = ->(event) { events << event.payload }
    ActiveSupport::Notifications.subscribed(capture, "claim.solid_queue") do
      claimed = SolidQueue::ReadyExecution.claim(["labels"], 1, worker.id)
      raise unless claimed.sole.job_id == ordered.fetch(offset - 1).id
    end
    payload = events.sole
    raise unless payload[:size] == 1 && payload[:process_id] == worker.id
    raise unless payload[:claimed_job_ids] == [ordered.fetch(offset - 1).id]
  end
  SolidQueue::Job.where(queue_name: "labels").delete_all
  # Global priority, literal prefix ordering, then an explicit queue list.
  [["print_2", -10], ["print_1", 5], ["print_2", -1], ["printX2", -2]].each do |name, priority|
    SolidQueue::Job.create!(queue_name: name, priority: priority, class_name: "Label", arguments: {}, scheduled_at: Time.current)
  end
  [[["*"], "print_2"], [["print_*"], "print_1"], [%w[print_2 printX2], "print_2"], [["*"], "printX2"]].each do |patterns, name|
    raise unless SolidQueue::ReadyExecution.claim(patterns, 1, worker.id).sole.job.queue_name == name
  end
  SolidQueue::Job.where(queue_name: %w[print_1 print_2 printX2]).delete_all
  64.times do
    SolidQueue::Job.create!(queue_name: "delivery", class_name: "Label", scheduled_at: Time.current,
      arguments: { "executions" => 3, "exception_executions" => { "Error" => 1 } })
  end
  queue = SolidQueue::Queue.find_by_name("delivery")
  raise unless SolidQueue::ReadyExecution.claim(["delivery"], 1, worker.id).size == 1
  2.times { queue.pause }
  raise unless queue.paused? && queue.size == 63
  raise unless SolidQueue::ReadyExecution.claim(["delivery"], 64, worker.id).empty?
  raise unless worker.claimed_executions.count == 1
  cleanup = SolidQueue::Queue.find_by_name("cleanup")
  5.times { SolidQueue::Job.create!(queue_name: "cleanup", class_name: "Label", arguments: {}, scheduled_at: Time.current) }
  future = SolidQueue::Job.create!(queue_name: "cleanup", class_name: "Label", arguments: {}, scheduled_at: 1.hour.from_now)
  raise unless cleanup.size == 5
  cleanup.clear
  raise unless SolidQueue::Job.where(queue_name: "cleanup").pluck(:id) == [future.id]
  future.destroy!
  2.times { queue.resume }
  raise if queue.paused?
  raise unless SolidQueue::ReadyExecution.claim(["delivery"], 64, worker.id).size == 63
  exit! 23
end

worker = SolidQueue::Process.sole
raise unless worker.claimed_executions.count == 64
raise unless SolidQueue::ReadyExecution.count.zero?
worker.update!(last_heartbeat_at: 1.hour.ago)
SolidQueue::Process.prune
raise if SolidQueue::Process.exists? || SolidQueue::ClaimedExecution.exists?
failed = SolidQueue::FailedExecution.order(:job_id).to_a
raise unless failed.size == 64 && failed.all? { |f| f.exception_class == "SolidQueue::Processes::ProcessPrunedError" }
# Submit the inverse bulk action from another backend while the first
# still owns the failed rows. Check the actual lock edge before resolving.
def contend(jobs, first, second, commit)
  failures = SolidQueue::FailedExecution
  contender = nil
  failures.transaction do
    failures.public_send(first, jobs)
    backend = Queue.new
    contender = Thread.new do
      ActiveRecord::Base.connection_pool.with_connection do |conn|
        backend << conn.raw_connection.backend_pid
        failures.public_send(second, jobs.reverse)
      end
    end
    pid = Integer(backend.pop)
    conn = ActiveRecord::Base.connection
    until conn.select_value("SELECT pg_backend_pid() = ANY(pg_blocking_pids(#{pid}))")
      raise "missing contention" unless contender.alive?
      Thread.pass
    end
    raise ActiveRecord::Rollback unless commit
  end
  contender.value
end

ready = []
failed.each_slice(4).with_index do |group, i|
  jobs = group.map(&:job)
  first, second = :retry_all, :discard_all_from_jobs
  first, second = second, first if i.odd?
  commit = i % 4 < 2
  contend(jobs, first, second, commit)
  ready.concat(jobs.map(&:id)) if (commit ? first : second) == :retry_all
end
raise if SolidQueue::FailedExecution.exists?
raise unless SolidQueue::ReadyExecution.order(:job_id).pluck(:job_id) == ready
raise unless SolidQueue::Job.order(:id).pluck(:id) == ready
raise unless SolidQueue::Job.all.all? { |j| j.arguments == { "executions" => 0, "exception_executions" => {} } }
puts "claimed 64, pruned 64, retried #{ready.size}, discarded #{failed.size - ready.size}"
