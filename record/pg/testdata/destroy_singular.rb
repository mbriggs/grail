require "active_job"
require "globalid"

ActiveJob::Base.logger = nil
ActiveJob::Base.queue_adapter = :test
db = ActiveRecord::Base.connection
db.execute(ENV.fetch("SCHEMA"))

class Story < ActiveRecord::Base
  has_one :cover, dependent: :destroy_async
  belongs_to :writer, polymorphic: true, optional: true, dependent: :destroy_async
end
class Cover < ActiveRecord::Base
  before_destroy do
    # The job has already read the owner. Commit its replacement on a
    # separate connection before the target's DELETE is sent.
    if $restore
      PG.connect(ENV.fetch("GRAIL_TEST_URL")) do |other|
        other.exec("INSERT INTO stories(id) VALUES(1)")
      end
    end
  end

  after_destroy do
    if $fault
      raise "still present" if Cover.exists?(id)
      raise "after delete"
    end
  end
end
class Author < ActiveRecord::Base; end
class Studio < ActiveRecord::Base; end

def state
  [Story, Cover, Author, Studio].map { |model| model.order(:id).ids }
end

jobs = ActiveRecord::DestroyAssociationAsyncJob.queue_adapter.enqueued_jobs
results = {}
cases = JSON.parse(ENV.fetch("CASES"))
cases["overlap"] = cases.fetch("cover")
cases.each do |name, (setup, change)|
  jobs.clear
  db.execute(ENV.fetch("RESET") + setup)
  Story.transaction do
    Story.find(1).destroy!
    raise "premature enqueue" unless jobs.empty?
    raise ActiveRecord::Rollback if name == "rollback"
  end
  db.execute(change) unless change.empty?
  raise "extra jobs" if jobs.size > 1
  result = {target: "", blocked: false, partial: []}
  jobs.each do |job|
    args = job.fetch("arguments").first
    raise "owner" unless args.fetch("owner_model_name") == "Story" && args.fetch("owner_id") == 1
    raise "key" unless args.fetch("association_primary_key_column") == "id" && args.fetch("association_ids") == [7]
    result[:target] = args.fetch("association_class")
    $restore = name == "overlap"
    $fault = name.start_with?("retry")
    begin
      ActiveJob::Base.execute(job)
    rescue ActiveRecord::DestroyAssociationAsyncError
      result[:blocked] = true
    rescue RuntimeError => error
      raise unless error.message == "after delete"
      result[:partial] = state
      $fault = false
      Cover.find(7).update!(story_id: 2) if name == "retry-move"
      db.execute(ENV.fetch("REPLACE_COVER")) if name == "retry-reuse"
      ActiveJob::Base.execute(job)
    end
  end
  results[name] = result.merge(remaining: state)
end
puts JSON.generate(results)
