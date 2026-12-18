# Run from the pinned Rails Campfire checkout with bundle exec ruby -Itest.
require_relative File.expand_path("test/lib/web_push/persistent_request_test", Dir.pwd)

class WebPush::PersistentRequestTest
  test "Grail compares device removal on provider response" do
    removed = Queue.new
    pool = WebPush::Pool.new(invalid_subscription_handler: ->(id) { removed << id })
    notification = Object.new
    { "404 Not Found" => WebPush::InvalidSubscription, "429 Too Many Requests" => WebPush::TooManyRequests, "410 Gone" => nil }.each do |status, error|
      with_push_service(status: status) do |server|
        send_request = method(:deliver_to)
        notification.define_singleton_method(:deliver) { |connection:| send_request.call(server, connection: connection) }
        attempt = -> { pool.send(:deliver, notification, status) }
        error ? assert_raises(error, &attempt) : attempt.call
      end
    end
    pool.shutdown
    assert_equal 1, removed.size
    assert_equal "410 Gone", removed.pop(true)
  end
end
