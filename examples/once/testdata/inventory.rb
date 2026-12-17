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
    "integration" => "integration-cases.txt", "script" => "script-cases.txt"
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
    if kind == "controllers"
      suites = %w[
        fragment_cache messages_caching messages/by_bots_controller messages/boosts/by_bots_controller
        messages/boosts_controller
        autocompletable/users_controller autocompletable/custom_emojis_controller
        active_storage_authentication active_storage_processed_representations ranged_downloads video_playback
        concerns/block_banned_requests fetch_metadata
        first_runs_controller accounts/join_codes_controller users_controller users/email_verifications_controller
        accounts_controller accounts/logos_controller accounts/users_controller
        accounts/custom_emojis_controller accounts/custom_styles_controller
        accounts/bots_controller accounts/bots/keys_controller
        accounts/imports_controller accounts/imports/retries_controller
        welcome_controller qr_code_controller searches_controller rooms_controller
        rooms/opens_controller rooms/closeds_controller rooms/directs_controller
        rooms/involvements_controller rooms/refreshes_controller
        users/profiles_controller users/avatars_controller users/sidebars_controller users/bans_controller
        users/push_subscriptions_controller unfurl_links_controller
        sessions_controller sessions/transfers_controller sessions/password_resets_controller
      ].map { |suite| "test/controllers/#{suite}_test.rb" }
      expected.select! { |file, _| suites.include?(file) }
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
