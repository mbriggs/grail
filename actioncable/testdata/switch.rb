require "action_cable"
require "json"

class Bus < ActionCable::SubscriptionAdapter::SubscriberMap
  alias subscribe add_subscriber
  alias unsubscribe remove_subscriber
end

class FeedSocket
  attr_reader :pubsub, :messages

  def initialize
    @pubsub = Bus.new
    @messages = []
  end

  def identifiers = []
  def config = ActionCable::Server::Configuration.new
  def logger = Logger.new(nil)
  def perform_work(receiver, method, *args) = receiver.send(method, *args)

  def transmit(frame)
    @messages << [frame[:identifier], frame[:message]] if frame.key?(:message)
  end
end

class FeedChannel < ActionCable::Channel::Base
  def pause(_data)
    stop_all_streams
    @topics = {}
  end

  def watch(data)
    @topics ||= {}
    slot, topic = data.values_at("slot", "topic")
    stop_stream_from @topics.delete(slot) if @topics.key?(slot)
    if topic
      stream_from topic
      @topics[slot] = topic
    end
  end
end

socket = FeedSocket.new
channels = {}
JSON.parse(STDIN.read).each do |id, data|
  if id
    channel = channels[id] ||= FeedChannel.new(socket, id).tap(&:subscribe_to_channel)
    channel.perform_action(data)
  else
    socket.pubsub.broadcast(data, JSON.generate(data))
  end
end
puts JSON.generate(socket.messages)
