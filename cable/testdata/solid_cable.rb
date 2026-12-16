# Run the upstream writer and listener threads with real PostgreSQL commits.
require "active_record"
require "active_support/executor"
require "pg"
require "solid_cable/trimming"
require "solid_cable/batched_broadcaster"
require "action_cable/subscription_adapter/solid_cable"
require "action_cable/server/socket/stream"

module Rails
  def self.application = self
  def self.executor = ActiveSupport::Executor
  def self.error = self
  def self.report(error) = raise(error)
end

module SolidCable
  def self.connects_to = {}
  def self.encrypt? = false
  def self.autotrim? = false
  def self.silence_polling? = false
  def self.polling_interval = 1
end
require "solid_cable/record"
class SolidCable::Message < SolidCable::Record; end
require "solid_cable/message/encryption"
require "solid_cable/message"

options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))
SolidCable::Message.table_name = "solid_cable_messages"
ActiveRecord::Base.connection.execute(<<~SQL)
  CREATE TABLE solid_cable_messages (
    id bigserial PRIMARY KEY, channel bytea NOT NULL, payload bytea NOT NULL,
    channel_hash bigint NOT NULL, created_at timestamp NOT NULL
  )
SQL

# Stop only at the listener's ordinary sleep point. Channel watermarks,
# polling, subscriber callbacks and shutdown run in upstream code.
class Reader < ActionCable::SubscriptionAdapter::SolidCable::Listener
  def initialize
    @idle, @resume = Queue.new, Queue.new
    super(nil, Concurrent::ImmediateExecutor.new)
    @idle.pop
  end

  def sleep(_interval)
    @idle << true
    @resume.pop
  end

  def poll
    @resume << true
    @idle.pop
  end

  def watch(topic)
    values = []
    add_subscriber(topic, ->(payload) { values << payload }, nil)
    values
  end
end

# A second subscriber on the fast listener has a stalled Rack socket.
# Exercise the Rails stream's actual nonblocking queue and flush path.
class StalledPeer
  attr_reader :values
  attr_accessor :ready

  def initialize
    @values = []
  end

  def env = { "rack.hijack" => -> { self } }
  def attach(*) = nil
  def writes_pending(*) = nil

  def write_nonblock(data, exception:)
    return :wait_writable unless ready
    values << data
    data.bytesize
  end
end

sizes, entered, release = [], Queue.new, Queue.new
probe = Module.new do
  define_method(:broadcast_batch) do |batch|
    sizes << batch.size
    if sizes.size == 2
      entered << true
      release.pop
    end
    super(batch)
  end
end
SolidCable::Message.singleton_class.prepend(probe)

fast, slow = Reader.new, Reader.new
SolidCable::Message.broadcast("room", "old")
SolidCable::Message.broadcast("other", "old")
a, b = fast.watch("room"), slow.watch("room")
peer = StalledPeer.new
stream = ActionCable::Server::Socket::Stream.new(peer, peer)
stream.hijack_rack_socket
fast.add_subscriber("room", ->(payload) { stream.write(payload) }, nil)
writer = SolidCable::BatchedBroadcaster.new(batch_size: 2, batch_delay: 3600)
writer.broadcast("room", "A")
writer.broadcast("room", "B")
writer.broadcast("room", "C")
writer.broadcast("other", "D")
entered.pop
fast.poll
first = a.dup
late = slow.watch("other")
writer.broadcast("room", "E")
writer.shutdown(wait: false)
begin
  writer.broadcast("room", "late")
  raise "accepted a broadcast after shutdown"
rescue SolidCable::BatchedBroadcaster::Stopped
  release << true
end
writer.shutdown
2.times { fast.poll; slow.poll }
raise "unexpected progress" unless peer.values.empty? && !stream.flush_write_buffer
peer.ready = true
raise "out of order" unless stream.flush_write_buffer && peer.values == a
fast.shutdown
slow.shutdown
puts JSON.generate([sizes, first, a, b, late])
