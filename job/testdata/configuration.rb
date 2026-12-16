require_relative "solid_queue_setup"
require "active_job"
require "active_support/configuration_file"
require "active_support/core_ext/string/inquiry"
require "solid_queue/configuration"
require "tmpdir"
require "stringio"

module Rails
  def self.root = Pathname.pwd
  def self.env = "test"
end

ActiveRecord::Migration.verbose = false
load File.join(ENV.fetch("GRAIL_SOLID_QUEUE_ROOT"), "lib/generators/solid_queue/install/templates/db/queue_schema.rb")
class DailyLabel < ActiveJob::Base
end

def check(**options)
  out, err = $stdout, $stderr
  $stdout, $stderr = StringIO.new, StringIO.new
  valid = SolidQueue::Configuration.new(config_file: nil, **options).check
  raise "missing success" if valid && !$stdout.string.include?("configuration is valid")
  raise "missing failure" unless valid || $stderr.string.include?("configuration is invalid")
  if options.dig(:workers, 0, :threads) == 50
    raise "missing pool warning" unless $stderr.string.include?("database connections")
  end
  valid
ensure
  $stdout, $stderr = out, err
end

results = [
  check(workers: [{}], skip_recurring: true),
  check(workers: [], dispatchers: [], skip_recurring: true),
  check(workers: [{threads: 50}], skip_recurring: true)
]
Dir.mktmpdir do |dir|
  file = File.join(dir, "recurring.yml")
  ["every day at 9am", "not a schedule"].each do |spec|
    File.write(file, "daily:\n  class: DailyLabel\n  schedule: #{spec}\n")
    results << check(only_recurring: true, recurring_schedule_file: file)
  end
end
raise "check persisted state" unless [SolidQueue::Process, SolidQueue::RecurringTask, SolidQueue::Job].all? { |m| m.count.zero? }
puts results.join(",")
