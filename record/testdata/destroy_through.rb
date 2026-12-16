require "active_job"
require "globalid"

ActiveJob::Base.logger = nil
ActiveJob::Base.queue_adapter = :test
db = ActiveRecord::Base.connection
db.execute(ENV.fetch("SCHEMA"))
class Post < ActiveRecord::Base
  self.primary_key = [:tenant, :number]
  has_many :links, foreign_key: [:tenant, :post_no]
  has_many :tags, through: :links, dependent: :destroy_async
end
class Link < ActiveRecord::Base
  self.primary_key = [:tenant, :post_no, :tag_no]
  belongs_to :tag, foreign_key: [:tenant, :tag_no]
end
class Tag < ActiveRecord::Base
  self.primary_key = [:tenant, :number]
  before_destroy { raise "fault" if $fault && number == 2 }
end

jobs = ActiveRecord::DestroyAssociationAsyncJob.queue_adapter.enqueued_jobs
results = {}
%w[shared move retry recreate].each do |scenario|
  jobs.clear
  db.execute(ENV.fetch("RESET"))
  Post.find([1, 7]).destroy!
  raise "expected one job" unless jobs.size == 1
  job = jobs.first
  args = job.fetch("arguments").first
  case scenario
  when "move" then db.execute("INSERT INTO links VALUES(1,8,1)")
  when "recreate" then db.execute("INSERT INTO posts VALUES(1,7)")
  end
  $fault = scenario == "retry"
  partial = []
  blocked = false
  begin
    ActiveJob::Base.execute(job)
  rescue ActiveRecord::DestroyAssociationAsyncError
    blocked = true
  rescue RuntimeError => e
    raise unless e.message == "fault"
    partial = Tag.order(:tenant, :number).ids
    $fault = false
    ActiveJob::Base.execute(job)
  end
  raise "wrong owner" unless args.fetch("owner_id") == [1,7]
  raise "wrong columns" unless args.fetch("association_primary_key_column") == %w[tenant number]
  raise "wrong targets" unless args.fetch("association_ids").sort == [[1,1],[1,2]]
  results[scenario] = { blocked: blocked, partial: partial, posts: Post.order(:tenant, :number).ids,
    tags: Tag.order(:tenant, :number).ids, links: Link.order(:tenant, :post_no, :tag_no).ids }
end
puts JSON.generate(results)
