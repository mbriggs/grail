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

  root = File.expand_path("../../..", __dir__)
  packages = {
    "view" => "internal/view", "richtext" => "richtext", "opengraph" => "examples/once/opengraph",
    "sqlite" => "record/sqlite", "worker" => "examples/once/cmd/worker", "mailer" => "mailer",
    "web" => "examples/once/web", "domain" => "examples/once/domain",
    "cli" => "cmd/grail", "framework" => "web", "reset" => "examples/once/cmd/reset-password",
    "publichttp" => "publichttp", "actioncable" => "actioncable", "storage" => "storage", "inventory" => "examples/sqlite"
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
    "integration" => "integration-cases.txt", "script" => "script-cases.txt", "lib" => "lib-cases.txt"
  }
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
    if kind == "lib"
      pending = %w[
        rails_ext/action_text_attachables rails_ext/actiontext_opengraph_embeds
        rails_ext/container_duration_audio_analyzer
        restricted_http/private_network_guard vips_loader_policy
        web_push/connections web_push/persistent_request web_push/pool
      ].map { |suite| "test/lib/#{suite}_test.rb" }
      expected.reject! { |file, _| pending.include?(file) }
    end
    raise "Missing, duplicate or stale #{kind} cases" unless mapped.sort == expected.sort
    missing = comparisons.uniq - registered
    raise "Missing Go tests: #{missing.join(", ")}" unless missing.empty?
    warn "#{kind} mapped #{mapped.size} cases to #{comparisons.uniq.size} Grail tests"
  end

  output = cases.map { |row| row.join("\t") + "\n" }.join
  warn "#{cases.size} tests in #{files.size} files, SHA256 #{Digest::SHA256.hexdigest(output)}"
  STDOUT.write(output)
  STDOUT.flush
  exit! 0 # Skip minitest/autorun.
rescue StandardError, LoadError, SyntaxError => error
  warn error.full_message
  exit! 1
end
