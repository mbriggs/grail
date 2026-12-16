require "active_job"
require "globalid"
ActiveJob::Base.logger = nil

class Label < ActiveJob::Base
  self.queue_adapter = :test

  before_enqueue do |job|
    puts "enqueue #{job.arguments.first}"
    throw :abort if job.arguments.first.zero?
    job.arguments[0] *= 10
  end
  after_enqueue { |job| puts "queued #{job.arguments.first}" }

  before_perform do |job|
    puts "perform #{job.arguments.first}"
    throw :abort if job.arguments.first == 10
    job.arguments[0] += 1
  end
  after_perform { |job| puts "done #{job.arguments.first}" }

  def perform(value)
    puts "print #{value}"
  end
end

3.times { |value| Label.perform_later(value) }
Label.queue_adapter.enqueued_jobs.each { |entry| ActiveJob::Base.execute(entry) }
