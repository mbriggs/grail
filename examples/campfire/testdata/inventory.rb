# Run with bundle exec ruby -Itest from the pinned Once checkout.
# Load definitions only. List registered cases, including generated tests.
# Pass all GO_TEST_JSON to check a run, or all --requirements for testlog.
require "digest"
require "json"

def verify_run(path, tests)
  remaining = tests.dup
  remaining.merge(remaining.map { |package, _| [package, nil] })
  File.foreach(path) do |line|
    event = JSON.parse(line)
    key = event.values_at("Package", "Test")
    case event.fetch("Action")
    when "fail", "skip"
      raise "#{event["Action"]}: #{key.compact.join(".")}"
    when "pass"
      remaining.delete(key)
    end
  end
  raise "Missing passes: #{remaining.map { |key| key.compact.join(".") }.join(", ")}" unless remaining.empty?
  warn "Verified #{tests.size} mapped Go tests in #{path}"
end

begin
  suite_to_verify, results = ARGV.shift(2)
  raise "Expected SUITE GO_TEST_JSON" if suite_to_verify && (!results || !ARGV.empty?)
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

  root = File.expand_path("../../..", __dir__)
  packages = {
    "imports" => "examples/campfire/imports",
    "messages" => "examples/campfire/web/controllers/messages",
    "boot" => "examples/campfire/internal/boot",
    "cache" => "cache", "view" => "internal/view", "richtext" => "richtext", "opengraph" => "examples/campfire/opengraph",
    "sqlite" => "record/sqlite", "worker" => "examples/campfire/cmd/worker", "mailer" => "mailer",
    "web" => "examples/campfire/web", "chat" => "examples/campfire/chat", "accounts" => "examples/campfire/accounts",
    "cli" => "cmd/grail", "framework" => "web", "reset" => "examples/campfire/cmd/reset-password",
    "push" => "webpush", "publichttp" => "publichttp", "actioncable" => "actioncable", "storage" => "storage", "media" => "storage/media", "inventory" => "examples/sqlite"
  }
  registered = packages.flat_map do |package, path|
    Dir[File.join(root, path, "*_test.go")].flat_map do |file|
      File.read(file).scan(/^func (Test\w+)\(t \*testing\.T\)/).flatten.map { |name| "#{package}.#{name}" }
    end
  end
  maps = {
    "controllers" => "controller-cases.txt", "helpers" => "helper-cases.txt",
    "bin" => "boot-cases.txt", "system" => "system-cases.txt", "channels" => "channel-cases.txt",
    "mailers" => "mailer-cases.txt", "middleware" => "middleware-cases.txt",
    "integration" => "integration-cases.txt", "script" => "script-cases.txt", "lib" => "lib-cases.txt",
    "models" => "model-cases.txt"
  }
  unknown = cases.map { |file, *| file.split("/")[1] }.uniq - maps.keys
  raise "Unmapped suites: #{unknown.join(', ')}" unless unknown.empty?
  raise "Unknown suite: #{suite_to_verify}" if suite_to_verify && suite_to_verify != "all" && !maps.key?(suite_to_verify)
  selected = Set.new
  maps.each do |kind, filename|
    mapped = []
    comparisons = []
    File.foreach(File.join(__dir__, filename), chomp: true) do |row|
      next if row.start_with?("#")
      target, tests, scope = row.split(" | ", 3)
      raise "Incomplete #{kind} comparison: #{row}" if tests.to_s.empty? || scope.to_s.empty?
      suite, lines = target.split
      lines.split(",").each { |line| mapped << ["test/#{kind}/#{suite}_test.rb", Integer(line)] }
      comparisons.concat(tests.split(",").map { |test| kind == "system" ? "web.TestBrowser#{test}" : test })
    end
    expected = cases.select { |file, *| file.start_with?("test/#{kind}/") }.map { |row| row.first(2) }
    raise "Missing, duplicate or stale #{kind} cases" unless mapped.sort == expected.sort
    missing = comparisons.uniq - registered
    raise "Missing Go tests: #{missing.join(", ")}" unless missing.empty?
    selected.merge(comparisons) if suite_to_verify == "all" || kind == suite_to_verify
    warn "#{kind} mapped #{mapped.size} cases to #{comparisons.uniq.size} Grail tests"
  end
  output = cases.map { |row| row.join("\t") + "\n" }.join
  warn "#{cases.size} tests in #{files.size} files, SHA256 #{Digest::SHA256.hexdigest(output)}"
  if suite_to_verify
    tests = selected.to_set do |test|
      package, name = test.split(".", 2)
      ["github.com/mbriggs/grail/#{packages.fetch(package)}", name]
    end
    raise "No mapped Go tests" if tests.empty?
    if results == "--requirements"
      output = tests.sort.map { |key| key.join(".") + "\n" }.join
    else
      verify_run(results, tests)
    end
  end
  STDOUT.write(output)
  STDOUT.flush
  exit! 0 # Skip minitest/autorun.
rescue StandardError, LoadError, SyntaxError => error
  warn error.full_message
  exit! 1
end
