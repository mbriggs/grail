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
    def record(name)
      request.env.fetch("trace") << name
      headers["X-Trace"] = [headers["X-Trace"], name].compact.join(" ")
    end

    def enter(name)
      record name
      head :forbidden if request.env["stop"] == name
    end

    def authenticate
      enter "authenticate"
    end

    def audit
      record "audit"
    end

    def outer
      record "+outer"
      yield
    ensure
      record "-outer"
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
      record "observe"
    end

    def inner
      record "+inner"
      yield
    ensure
      record "-inner"
    end

    def respond
      record "action"
      render plain: "ok"
    end
end

puts JSON.generate(JSON.parse(STDIN.read).map do |action, stop|
  trace = []
  env = Rack::MockRequest.env_for("/", "trace" => trace, "stop" => stop)
  status, headers, body = FilterProductsController.action(action).call(env)
  body.close if body.respond_to?(:close)
  { status: status, trace: trace, header: headers["x-trace"] }
end)

# In strict mode, even inherited selectors must name available actions.
%i[only except].each do |selector|
  base = Class.new(ActionController::Base) do
    self.raise_on_missing_callback_actions = true
    before_action(**{ selector => %i[show edit] }) { head :forbidden }
  end
  partial = Class.new(base) do
    def show
      head :ok
    end
  end
  begin
    partial.action(:show).call(Rack::MockRequest.env_for("/"))
    raise "accepted missing inherited #{selector} action"
  rescue AbstractController::ActionNotFound => e
    raise unless e.message.include?("edit")
  end
end
