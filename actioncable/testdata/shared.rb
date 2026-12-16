require "action_cable"
require "json"

class SharedChannel < ActionCable::Channel::Base
  def subscribed
    reject if params[:denied]
  end

  def echo(data)
    transmit data.fetch("value")
  end
end

class SharedSocket
  attr_reader :subscriptions, :frames

  def initialize
    @subscriptions = ActionCable::Connection::Subscriptions.new(self)
    @frames = []
  end

  def identifiers = []
  def config = ActionCable::Server::Configuration.new
  def logger = Logger.new(nil)
  def transmit(frame) = @frames << frame
end

socket = SharedSocket.new
trace = JSON.parse(STDIN.read)
duplicates = 0
trace.fetch("commands").each do |command|
  socket.subscriptions.execute_command(command)
rescue ActionCable::Connection::Subscriptions::AlreadySubscribedError
  duplicates += 1
end
raise "expected duplicate subscribe commands" unless duplicates >= 2
raise "still subscribed" unless socket.subscriptions.identifiers.empty?
expected = JSON.parse(JSON.generate(socket.frames))
raise "Rails #{expected.inspect}, Grail #{trace.fetch("frames").inspect}" unless expected == trace.fetch("frames")
