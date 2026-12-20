INDEX_ERRORS = false
require_relative "pack_models"

results = JSON.parse(STDIN.read).map do |query|
  product = Product.find(1)
  params = Rack::Utils.parse_nested_query(query).fetch("product")
  status = begin
    product.update(params.slice("packs_attributes")) ? 303 : 422
  rescue ActiveRecord::NestedAttributes::TooManyRecords
    400
  rescue ActiveRecord::RecordNotFound
    409
  end
  rows = Pack.order(:product_id, :label).map do |pack|
    [pack.product_id, pack.label, pack.units, pack.barcodes.order(:code).pluck(:code)]
  end
  [status, rows]
end
puts JSON.generate(results)
