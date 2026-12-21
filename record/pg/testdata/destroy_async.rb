require "active_job"
require "globalid"

ActiveJob::Base.logger = nil
ActiveJob::Base.queue_adapter = :test
ActiveRecord::Base.destroy_association_async_batch_size = 2
db = ActiveRecord::Base.connection
db.execute("CREATE TEMP TABLE orders(id integer PRIMARY KEY, retired boolean DEFAULT false);
            CREATE TEMP TABLE lines(id integer PRIMARY KEY, order_id integer)")
class Line < ActiveRecord::Base
  before_destroy { raise "fault" if id == $fault }
end
class Order < ActiveRecord::Base
  has_many :lines, -> { order(id: :desc) }, dependent: :destroy_async, ensuring_owner_was: :retired?
end

jobs = ActiveRecord::DestroyAssociationAsyncJob.queue_adapter.enqueued_jobs
results = {}
%w[rollback empty hard soft restore recreate move late retry].each do |scenario|
  jobs.clear
  db.execute("DELETE FROM lines; DELETE FROM orders; INSERT INTO orders(id) VALUES(1),(2);
              INSERT INTO lines VALUES(1,1),(2,1),(3,1),(4,2)")
  Line.where(order_id: 1).delete_all if scenario == "empty"
  Order.transaction do
    order = Order.find(1)
    if %w[soft restore].include?(scenario)
      order.update!(retired: true)
      order.run_callbacks(:destroy)
    else
      order.destroy!
    end
    raise "published before commit" unless jobs.empty?
    raise ActiveRecord::Rollback if scenario == "rollback"
  end

  case scenario
  when "restore" then Order.find(1).update!(retired: false)
  when "recreate" then Order.create!(id: 1)
  when "late" then Line.create!(id: 5, order_id: 1)
  when "move" then Line.find(2).update!(order_id: 2)
  end
  batches = jobs.map { |job| job.fetch("arguments").first.fetch("association_ids") }
  blocked = 0
  partial = []
  jobs.each do |job|
    $fault = 2 if scenario == "retry"
    begin
      ActiveJob::Base.execute(job)
    rescue ActiveRecord::DestroyAssociationAsyncError
      blocked += 1
    rescue RuntimeError => e
      raise unless e.message == "fault"
      partial = Line.order(:id).ids
      $fault = nil
      ActiveJob::Base.execute(job)
    end
  end
  owners = Order.order(:id).map { |order| order.retired? ? -order.id : order.id }
  results[scenario] = { owners: owners, batches: batches, blocked: blocked, partial: partial, remaining: Line.order(:id).ids }
end
puts JSON.generate(results)
