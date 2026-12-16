require "active_record"
require "pg"
require "json"

options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_TEST_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
ActiveRecord::Base.establish_connection(options.merge(adapter: "postgresql"))

class User < ActiveRecord::Base
end

class Membership < ActiveRecord::Base
  belongs_to :room
  belongs_to :user
end

class Room < ActiveRecord::Base
  has_many :memberships
  has_many :users, through: :memberships
end

ids = (2..65537).to_a
results = { included: User.where(id: ids).order(:id).ids,
            excluded: User.where.not(id: ids).order(:id).ids }
Room.transaction do
  room = Room.find(1)
  begin
    room.user_ids = [1, 2, 99]
    raise "accepted a missing user"
  rescue ActiveRecord::RecordNotFound
    results[:kept] = room.reload.user_ids.sort
  end
  # Raw through collections preserve multiplicity, but this table is unique.
  begin
    Room.transaction(requires_new: true) { room.user_ids = [3, 2, 1, 2] }
    raise "expected duplicate through rows"
  rescue ActiveRecord::RecordNotUnique
    raise "leaked membership" unless room.reload.user_ids == [1]
  end
  room.user_ids = [3, 2, 1, 2].uniq
  results[:replaced] = room.reload.user_ids.sort
  room.user_ids = []
  raise "expected an empty collection" unless room.reload.user_ids.empty?
  raise ActiveRecord::Rollback
end
puts JSON.generate(results)
