require "action_cable"
require "json"

class HistoryChannel < ActionCable::Channel::Base
  def history(data)
    data.fetch("items").each { |item| transmit(item) }
  end
end

class HistorySocket
  def identifiers = []
  def config = ActionCable::Server::Configuration.new
  def logger = Logger.new(nil)
  def transmit(frame) = puts(JSON.generate(frame))
end

socket = HistorySocket.new
STDIN.each_line do |line|
  id, data = JSON.parse(line)
  HistoryChannel.new(socket, id).perform_action(data)
end
