require_relative "connection"

class OrderSummary < ActiveRecord::Base
end

class OrderNote < ActiveRecord::Base
  self.primary_key = [:tenant_id, :id]
end

raise "inferred identity" if OrderSummary.primary_key
rows = OrderSummary.where(tenant_id: 1).order(:order_id, :line_no).pluck(:order_id, :line_no, :buyer, :title)
raise rows.inspect unless rows == [[7, 1, "Ada", "Assam"], [7, 2, "Ada", "Assam"], [8, 1, "Ada", nil]]

note = OrderNote.find([1, 7])
note.update!(note: "changed")
raise "update through view failed" unless note.reload.note == "changed"
raise "crossed tenants" unless OrderNote.find([2, 7]).note == "secret"
