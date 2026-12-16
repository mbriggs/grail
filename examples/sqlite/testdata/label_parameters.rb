require "active_support"
require "action_dispatch"
require "action_controller"
require "active_job"
require "globalid"
require "json"
require "rack/utils"

ActiveJob::Serializers.add_serializers ActiveJob::Serializers::ActionControllerParametersSerializer

class PrintLabel < ActiveJob::Base
  self.queue_adapter = :test
  self.logger = nil
  self.log_arguments = false
  retry_on IOError, wait: 0, attempts: 2

  class_attribute :labels, default: []

  def perform(id, revision, fields)
    raise "lost indifferent access" unless fields[:inventory_count] == fields.fetch("inventory_count")
    raise "extra keys" unless fields.keys == ["inventory_count"]
    self.labels << {product_id: id, revision: revision, count: Integer(fields[:inventory_count], 10)}
    raise IOError if executions == 1
  end
end

params = ActionController::Parameters.new(Rack::Utils.parse_nested_query(STDIN.read))
queue = PrintLabel.queue_adapter.enqueued_jobs
begin
  PrintLabel.perform_later(1, 1, params.require(:product))
  raise "accepted unfiltered parameters"
rescue ActionController::UnfilteredParameters
  raise "enqueued before filtering" unless queue.empty?
end

fields = params.expect(product: [:inventory_count])
PrintLabel.perform_later(1, 1, fields)
fields[:inventory_count] = "changed"
2.times do
  raise "expected one job" unless queue.size == 1
  job = queue.shift.slice(*PrintLabel.new.serialize.keys)
  PrintLabel.execute(JSON.parse(JSON.generate(job)))
end
raise "unexpected work" unless queue.empty?
puts JSON.generate(PrintLabel.labels)
