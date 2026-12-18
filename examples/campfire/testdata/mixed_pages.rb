# Run alone on Once's disposable test database. See BenchmarkMixedMessagePages.
require "test_helper"

class MixedPagesTest < ActionDispatch::IntegrationTest
  self.use_transactional_tests = false

  test "two posts during a room read and a stable search" do
    host! "once.campfire.test"
    sessions = [:david, :jason].map do |user|
      sign_in user
      cookies.to_hash
    end
    clients = Array.new(4) do |i|
      open_session do |client|
        client.host! "once.campfire.test"
        sessions[i%2].each { |name, value| client.cookies[name] = value }
      end
    end
    ActionController::Base.allow_forgery_protection = true
    Rails.cache = ActiveSupport::Cache::MemoryStore.new
    ActionController::Base.perform_caching = true
    room = rooms(:watercooler)
    rich = ->(text) { "<p>#{text} <strong>ready</strong> &amp; <em>checked</em></p><ul><li>Ship</li><li>Verify</li></ul>" }
    40.times do |i|
      room.messages.create! body: rich.call("Grailrender post #{i}"), creator: users(:david), client_message_id: "grailrender#{i}"
    end
    paths = [room_url(room), searches_url(q: "Grailrender")]
    post_path = room_messages_url(room, format: :turbo_stream)
    clients.each do |client|
      client.get paths.first
      client.assert_response :success
    end
    samples = [[], [], []]
    rounds = Integer(ENV.fetch("ROUNDS", "500"))
    rounds.times do |round|
      start = Process.clock_gettime(Process::CLOCK_MONOTONIC)
      clients.each_with_index.map do |client, i|
        Thread.new do
          if i < 2
            client.get paths[i]
          else
            id = "mixed-#{round}-#{i}"
            client.post post_path, params: { message: { body: rich.call(id), client_message_id: id } },
              headers: { "Sec-Fetch-Site" => "same-origin", "Origin" => "http://once.campfire.test" }
          end
          Process.clock_gettime(Process::CLOCK_MONOTONIC) - start
        end
      end.map(&:value).each_with_index do |elapsed, i|
        samples[[i,2].min] << elapsed
        clients[i].assert_response :success
        assert_equal(i < 2 ? 40 : 1, clients[i].response.body.scan("<strong>ready</strong>").length)
      end
    end
    assert_equal 2 * rounds, room.messages.where("client_message_id LIKE 'mixed-%'").count
    samples.each_with_index do |values, i|
      values.sort!
      puts "#{%w[room search post][i]} median/p95/p99 ms #{[50,95,99].map { |p| (values[(values.length*p-1)/100]*1000).round(2) }}"
    end
  end
end
