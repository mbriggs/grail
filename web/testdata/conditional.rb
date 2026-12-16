require "active_support"
require "action_dispatch"
require "action_controller"
require "json"

class TimelineController < ActionController::Base
  def index
    options = request.env.fetch("options")
    if stale?(**options, template: false)
      request.env["renders"] += 1
      render plain: "timeline"
    end
  end
end

ActionDispatch::Http::Cache::Request.strict_freshness = true
tag = nil
puts JSON.generate(JSON.parse(STDIN.read).map do |tc|
  opts = { strong_etag: tc["Version"].presence, public: tc["Public"] }
  opts[:last_modified] = Time.httpdate(tc["Modified"]) unless tc["Modified"].empty?
  env = Rack::MockRequest.env_for("/", method: tc["Method"], "options" => opts, "renders" => 0)
  env["HTTP_IF_NONE_MATCH"] = tc["Tag"].gsub("TAG", tag) unless tc["Tag"].empty?
  env["HTTP_IF_MODIFIED_SINCE"] = tc["Since"] unless tc["Since"].empty?
  status, headers, body = TimelineController.action("index").call(env)
  tag ||= headers["etag"]
  body.close if body.respond_to?(:close)
  { Status: status, Calls: env.fetch("renders"), Modified: headers["last-modified"].to_s,
    Public: headers.fetch("cache-control", "").split(/, */).include?("public") }
end)
