# Run with bundle exec ruby -Itest from the pinned Once checkout.
# Load definitions only. List registered cases, including generated tests.
require "digest"

begin
  files = Dir["test/**/*_test.rb"] - %w[
    test/integration/grail_setup_trace_test.rb
    test/integration/grail_room_routes_test.rb
  ]
  files.each { |path| require File.expand_path(path) }
  Minitest.seed = 1
  cases = Minitest::Runnable.runnables.flat_map do |suite|
    suite.runnable_methods.map do |name|
      file, line = suite.instance_method(name).source_location
      [file.delete_prefix(Dir.pwd + "/"), line, suite.name, name]
    end
  end.sort
  sources = cases.map(&:first).uniq
  raise "Missing or unexpected test sources" unless sources == files.sort

  output = cases.map { |row| row.join("\t") + "\n" }.join
  warn "#{cases.size} tests in #{files.size} files, SHA256 #{Digest::SHA256.hexdigest(output)}"
  STDOUT.write(output)
  STDOUT.flush
  exit! 0 # Skip minitest/autorun.
rescue StandardError, LoadError, SyntaxError => error
  warn error.full_message
  exit! 1
end
