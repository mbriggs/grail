require "active_support"
require "action_dispatch"
require "action_cable/server/configuration"
require "action_cable/server/broadcasting"
require "action_cable/server/connections"
require "action_cable/server/base"
require "json"

config = ActionCable::Server::Configuration.new
config.logger = Logger.new(nil)
config.allow_same_origin_as_host = false
config.allowed_request_origins = %w[https://shop.example https://staff.example:8443]
server = ActionCable::Server::Base.new(config: config)
puts JSON.generate(JSON.parse(STDIN.read).map do |origin|
  env = Rack::MockRequest.env_for("https://socket.example/cable", "HTTP_ORIGIN" => origin)
  server.allow_request_origin?(env)
end)
