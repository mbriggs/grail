# Run in a separate process from the pinned Once checkout with its test DB.
require "test_helper"
require "benchmark"

class MessagePagesTest < ActionDispatch::IntegrationTest
  self.use_transactional_tests = false

  test "measure complete responses and verify page cache reuse" do
    host! "once.campfire.test"
    sign_in :david
    ActionController::Base.allow_forgery_protection = true
    Rails.cache = ActiveSupport::Cache::MemoryStore.new
    ActionController::Base.perform_caching = true
    room = rooms(:watercooler)
    rich = ENV["RICH"] == "1"
    40.times do |i|
      body = "Grailrender post #{i}"
      body = "<p>#{body} <strong>ready</strong> &amp; <em>checked</em></p><ul><li>Ship</li><li>Verify</li></ul>" if rich
      room.messages.create! body: body, creator: users(:david), client_message_id: "grailrender#{i}"
    end

    [room_url(room), searches_url(q: "Grailrender")].each do |path|
      3.times { get path }
      readers = Array.new(4) do
        open_session do |reader|
          reader.host! "once.campfire.test"
          cookies.to_hash.each { |name, value| reader.cookies[name] = value }
        end
      end if rich
      [false, true].each do |reuse|
        renders = 0
        track = ->(*args) { renders += 1 if args.last[:identifier].to_s.end_with?("show.html.erb", "index.html.erb") }
        samples = ActiveSupport::Notifications.subscribed(track, "render_template.action_view") do
          Array.new(5) do
            30.times.sum do
              ResponseCache.instance.clear unless reuse
              elapsed = Benchmark.realtime do
                if rich
                  readers.map { |reader| Thread.new { reader.get path } }.each(&:value)
                else
                  get path
                end
              end
              (readers || [self]).each do |reader|
                reader.assert_response :success
                assert_equal 40, reader.response.body.scan("Grailrender post ").length
                assert_equal 40, reader.response.body.scan("<strong>ready</strong>").length if rich
              end
              elapsed
            end / 30
          end
        end
        assert_equal(reuse ? 0 : 150, renders)
        puts "#{path} reuse=#{reuse} renders=#{renders} bytes=#{response.body.bytesize} median_ms=#{samples.sort[2] * 1000}"
      end
    end
  end
end
