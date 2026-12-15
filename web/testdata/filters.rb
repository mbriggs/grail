# Run the controller stack without a router. A second route to the same
# action cannot change the callback selection.
require "active_support"
require "action_dispatch"
require "action_controller"
require "json"

class FilterApplicationController < ActionController::Base
  around_action :outer
  before_action :authenticate
  after_action :audit

  private
    def trace
      request.env.fetch("trace")
    end

    def enter(name)
      trace << name
      head :forbidden if request.env["stop"] == name
    end

    def authenticate
      enter "authenticate"
    end

    def audit
      trace << "audit"
    end

    def outer
      trace << "+outer"
      yield
    ensure
      trace << "-outer"
    end
end

class FilterProductsController < FilterApplicationController
  skip_before_action :authenticate, only: :index
  around_action :inner
  before_action :load_record, except: :index
  before_action :authorize, only: :update
  after_action :observe

  def index
    respond
  end
  alias show index
  alias update index

  private
    def load_record
      enter "load"
    end

    def authorize
      enter "authorize"
    end

    def observe
      trace << "observe"
    end

    def inner
      trace << "+inner"
      yield
    ensure
      trace << "-inner"
    end

    def respond
      trace << "action"
      render plain: "ok"
    end
end

puts JSON.generate(JSON.parse(STDIN.read).map do |action, stop|
  trace = []
  env = Rack::MockRequest.env_for("/", "trace" => trace, "stop" => stop)
  status, _, body = FilterProductsController.action(action).call(env)
  body.close if body.respond_to?(:close)
  { status: status, trace: trace }
end)
