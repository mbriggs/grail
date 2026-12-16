require "json"
require "active_job"
require "globalid"
GlobalID.app = "inventory"
ActiveJob::Base.logger = nil

class Item
  include GlobalID::Identification
  attr_reader :id, :count

  def initialize(id, count)
    @id, @count = id, count
  end

  class << self
    attr_accessor :stock
    def where(id:)
      raise "lookup offline" unless stock
      id.filter_map { |key| new(key.to_i, stock[key.to_i]) if stock.key?(key.to_i) }
    end
  end
end

class PrintSheet < ActiveJob::Base
  before_perform { |job| puts "before #{job.arguments.first.map(&:count).join(",")}" }
  def perform(items)
    puts "print #{items.first.equal?(items.last)}"
  end
end

sheet = PrintSheet.new([Item.new(2, 0), Item.new(1, 0), Item.new(2, 0)])
payload = JSON.generate(sheet.serialize)
[nil, {1 => 4, 2 => 5}, {1 => 6, 2 => 5}, {2 => 5}].each do |stock|
  Item.stock = stock
  begin
    ActiveJob::Base.execute(JSON.parse(payload))
  rescue ActiveJob::DeserializationError::RecordNotFound
    puts "missing"
  rescue ActiveJob::DeserializationError
    puts "unavailable"
  end
end
