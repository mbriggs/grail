# Exercise Solid Cache's public calls, injecting errors at connection checkout.
require "active_record"
require "active_support/cache"
require "solid_cache/store/api"
require "solid_cache/store/connections"
require "solid_cache/store/entries"
require "solid_cache/store/failsafe"

class Unavailable < ActiveSupport::Cache::Store
  include SolidCache::Store::Api, SolidCache::Store::Connections,
    SolidCache::Store::Entries, SolidCache::Store::Failsafe
  attr_accessor :failure
  def connection_names = [:primary]
  def group_by_connection(keys) = { primary: keys }
  def with_connection_for(key) = raise(failure)
  def with_connection(name) = raise(failure)
end

reports = []
subscriber = Object.new
subscriber.define_singleton_method(:report) do |error, handled:, severity:, **|
  reports << [error.class, handled, severity]
end
ActiveSupport.error_reporter = ActiveSupport::ErrorReporter.new(subscriber)
handled = []
store = Unavailable.new(clear_with: :delete, error_handler: ->(method:, returning:, exception:) {
  handled << [method, returning, exception.class]
})
calls = {
  read: -> { store.read("k") },
  read_multi: -> { store.read_multi("k", "b") },
  write: -> { store.write("k", "v") },
  write_multi: -> { store.write_multi("k" => "v") },
  delete: -> { store.delete("k") },
  delete_multi: -> { store.delete_multi(["k", "b"]) },
  clear: -> { store.clear },
  increment: -> { store.increment("k") },
  fetch: -> { store.fetch("k") { "loaded" } }
}
expected = {
  read: [nil, [[:read_entry, nil]]],
  read_multi: [{}, [[:read_multi_mget, {}]]],
  write: [nil, [[:write_entry, nil]]],
  write_multi: [false, [[:write_multi_entries, false]]],
  delete: [false, [[:delete_entry, false]]],
  delete_multi: [0, [[:delete_multi_entries, 0]]],
  clear: [nil, [[:clear, nil]]],
  increment: [nil, [[:increment, nil]]],
  fetch: ["loaded", [[:read_entry, nil], [:write_entry, nil]]]
}
failures = %w[AdapterTimeout ConnectionNotEstablished Deadlocked LockWaitTimeout QueryCanceled StatementTimeout]

failures.each do |name|
  failure = ActiveRecord.const_get(name)
  store.failure = failure
  results = calls.transform_values do |call|
    reports.clear
    handled.clear
    value = call.call
    raise reports.inspect unless reports == Array.new(handled.size, [failure, true, :warning])
    raise handled.inspect unless handled.all? { |_, _, klass| klass == failure }
    [value, handled.map { |method, fallback, _| [method, fallback] }]
  end
  raise "#{name}: #{results.inspect}" unless results == expected
end
store.failure = ActiveRecord::StatementInvalid
begin
  store.read("k")
  raise "unexpected rescue"
rescue ActiveRecord::StatementInvalid
end
puts "checked #{calls.size} calls across #{failures.size} failures"
