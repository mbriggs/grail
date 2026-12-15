require "active_support"
require "action_dispatch"
require "action_controller"
require "json"

class TimelineController < ActionController::Base
  def index
    if stale?(strong_etag: request.env.fetch("revision"), template: false)
      request.env["renders"] += 1
      render plain: "timeline"
    end
  end
end

ActionDispatch::Http::Cache::Request.strict_freshness = true
tag = nil
puts JSON.generate(JSON.parse(STDIN.read).map do |revision, validator|
  env = Rack::MockRequest.env_for("/", "revision" => revision, "renders" => 0)
  env["HTTP_IF_NONE_MATCH"] = validator.gsub("TAG", tag) unless validator.empty?
  status, headers, body = TimelineController.action("index").call(env)
  tag ||= headers.fetch("etag")
  body.close if body.respond_to?(:close)
  [status, env.fetch("renders")]
end)
