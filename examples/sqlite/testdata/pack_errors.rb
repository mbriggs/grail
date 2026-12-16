require "json"
queries = JSON.parse(STDIN.read)
INDEX_ERRORS = {"association" => true, "submitted" => :nested_attributes_order}.fetch(queries.shift)
require_relative "pack_models"

puts JSON.generate(queries.map do |query|
  product = Product.preload(packs: :barcodes).find(1)
  params = Rack::Utils.parse_nested_query(query).fetch("product")
  raise "expected rejection" if product.update(params.slice("packs_attributes"))
  product.errors.attribute_names.map(&:to_s).sort
end)
