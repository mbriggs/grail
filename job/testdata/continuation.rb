require "active_job"
require "globalid"
ActiveJob::Base.logger = nil
class Probe < ActiveJob::Base
  include ActiveJob::Continuable
  self.queue_adapter = :test
  def perform
    if resumptions > 0
      raise "wrong resume schedule" unless (scheduled_at - enqueued_at - 5).abs < 1
    end
    puts "attempt #{resumptions}"
    step(:start) { puts "start" }
    step(:scan, start: 0) do |s|
      puts "scan #{s.cursor} #{s.resumed?}"
      if s.cursor == 0
        s.set!(1)
        interrupt!(reason: :pause)
      end
    end
    step(:publish, isolated: true) { puts "publish" }
    step(:done) { puts "done" }
  end
end
trace = []
ActiveSupport::Notifications.subscribe(/\.active_job$/) do |event|
  p = event.payload
  case event.name
  when "step_started.active_job"
    trace << "start #{p[:step].name} #{p[:step].resumed?}"
  when "step.active_job"
    trace << "end #{p[:step].name} #{p[:interrupted]}"
  when "step_skipped.active_job"
    trace << "skip #{p[:step]}"
  when "interrupt.active_job"
    trace << "interrupt #{p[:reason]} #{p[:current_step]&.name} #{p[:completed_steps].size}"
  when "resume.active_job"
    trace << "resume #{p[:current_step]&.name} #{p[:completed_steps].size}"
  end
end
Probe.perform_now
while job = Probe.queue_adapter.enqueued_jobs.shift
  ActiveJob::Base.execute(job)
end
puts trace
