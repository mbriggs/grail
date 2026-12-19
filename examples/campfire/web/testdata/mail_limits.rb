require "active_support"
require "action_dispatch"
require "action_controller"

# Once uses the controller path as the scope. The two declarations run
# in order, so a rejection by IP never consumes the recipient's quota.
class MailController < ActionController::Base
  self.cache_store = ActiveSupport::Cache::MemoryStore.new
  rate_limit to: 10, within: 3.minutes, with: -> { head :too_many_requests }
  rate_limit to: 3, within: 15.minutes, by: -> { params.expect(:email_address).downcase },
    name: "address", with: -> { head :too_many_requests }

  def create
    head :ok
  end
end

class EmailVerificationsController < MailController
end

class PasswordResetsController < MailController
end

controllers = { "verify" => EmailVerificationsController, "reset" => PasswordResetsController }
STDIN.each_line do |line|
  action, ip, email = line.split
  env = Rack::MockRequest.env_for("/", method: "POST", "REMOTE_ADDR" => ip, params: { email_address: email })
  status, = controllers.fetch(action).action(:create).call(env)
  raise "unexpected status #{status}" unless [200, 429].include?(status)
  puts status == 200 ? "Check your email" : "Too many requests"
end
