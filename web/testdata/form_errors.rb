require "active_model"
require "json"

class Product
  include ActiveModel::Model
  attr_accessor :name
end

I18n.available_locales = %i[en fr]
product = Product.new
errors = product.errors
errors.add(:name, :blank)
errors.add(:name, :too_short, count: 2)
errors.add(:base, :closed)

puts JSON.generate(%i[en fr en].map do |locale|
  I18n.backend.store_translations(locale, activemodel: { errors: { models: {
    product: { attributes: { name: { blank: "#{locale}-blank", too_short: "#{locale}-short" } },
               closed: "#{locale}-closed" }
  } } })
  I18n.with_locale(locale) do
    [errors.details[:name].map { |d| d.fetch(:error) }, errors.messages[:name].join(" "), errors.messages[:base]]
  end
end)
