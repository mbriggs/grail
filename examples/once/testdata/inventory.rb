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

  mapped = []
  browsers = []
  File.foreach(File.join(__dir__, "system-cases.txt"), chomp: true) do |row|
    next if row.start_with?("#")
    target, tests, scope = row.split(" | ", 3)
    raise "Incomplete system comparison: #{row}" if tests.to_s.empty? || scope.to_s.empty?
    suite, lines = target.split
    lines.split(",").each { |line| mapped << ["test/system/#{suite}_test.rb", Integer(line)] }
    browsers.concat(tests.split(",").map { |test| "TestBrowser#{test}" })
  end
  system_cases = cases.select { |file, *| file.start_with?("test/system/") }.map { |row| row.first(2) }
  raise "Missing, duplicate or stale system cases" unless mapped.sort == system_cases.sort
  registered = Dir[File.join(__dir__, "../web/*_test.go")].flat_map do |path|
    File.read(path).scan(/^func (TestBrowser\w+)\(t \*testing\.T\)/).flatten
  end
  missing = browsers.uniq - registered
  raise "Missing Go browser tests: #{missing.join(", ")}" unless missing.empty?
  warn "#{mapped.size} system cases mapped to #{browsers.uniq.size} Grail browser tests"

  output = cases.map { |row| row.join("\t") + "\n" }.join
  warn "#{cases.size} tests in #{files.size} files, SHA256 #{Digest::SHA256.hexdigest(output)}"
  STDOUT.write(output)
  STDOUT.flush
  exit! 0 # Skip minitest/autorun.
rescue StandardError, LoadError, SyntaxError => error
  warn error.full_message
  exit! 1
end
