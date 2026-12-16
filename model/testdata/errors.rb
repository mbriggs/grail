require "active_model"
require "json"

class Product
  include ActiveModel::Model
  attr_accessor :name, :inventory_count
end

errors = Product.new.errors
states = JSON.parse(STDIN.read).map do |field, code, message|
  errors.add(field.to_sym, code.to_sym, message: message)
  checks = [:name, :inventory_count, :base].flat_map do |attribute|
    [errors.include?(attribute)] + [:blank, :invalid, :closed].map { |kind| errors.of_kind?(attribute, kind) }
  end
  [errors.as_json, checks]
end
puts JSON.generate(states)
