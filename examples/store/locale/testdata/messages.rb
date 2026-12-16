require "active_job"
require "active_model"
require "globalid"
require "i18n/backend/fallbacks"
require "json"

I18n::Backend::Simple.include(I18n::Backend::Fallbacks)
I18n.available_locales = [:en, :fr, :"fr-CA", :ja]
I18n.fallbacks = I18n::Locale::Fallbacks.new(:en)
I18n.backend.store_translations(:fr,
  editor: "Modifier le produit",
  activemodel: { errors: { models: { product: {
    multiple: "Soumettez une seule valeur.",
    attributes: { inventory_count: { invalid: "La quantité en stock ne peut pas être négative." } }
  } } } },
  subject: "Échec des avis de retour en stock pour %{name}")
I18n.backend.store_translations(:"fr-CA", delivery: {
  one: "Lot %{batch} terminé le %{at}. %{count} avis non livré sur %{total}. /products/%{product}",
  other: "Lot %{batch} terminé le %{at}. %{count} avis non livrés sur %{total}. /products/%{product}"
})
I18n.backend.store_translations(:en,
  activemodel: { errors: { models: { product: { multiple: "Use one value." } } } },
  subject: "Restock delivery failures for %{name}",
  delivery: {
    one: "Batch %{batch} failed to deliver %{count} notification out of %{total} for /products/%{product}",
    other: "Batch %{batch} failed to deliver %{count} notifications out of %{total} for /products/%{product}"
  })

class Product
  include ActiveModel::Model
  attr_accessor :inventory_count
end

class Report < ActiveJob::Base
  self.queue_adapter = :test

  def perform(count)
    errors = Product.new.errors
    errors.add(:inventory_count, :invalid, message: "Stock cannot be negative.")
    errors.add(:inventory_count, :multiple)
    # Rails treats an explicit message as an override of the model default.
    # Stockroom instead uses the original Go issue as the last fallback.
    explicit = Product.new.errors
    explicit.add(:inventory_count, :multiple, message: "Use one value.")
    raise "explicit override" unless explicit.messages.fetch(:inventory_count) == ["Use one value."]
    puts JSON.generate([
      I18n.t(:editor, default: "Edit product"),
      I18n.t(:missing, default: "100% ready"),
      *errors.messages.fetch(:inventory_count),
      I18n.t!(:subject, name: "Tea %{count} %s & <Thé>"),
      I18n.t!(:delivery, count: count, total: 3, batch: 1234, product: 5678, at: "2025-01-01 à 12 h 30 UTC")
    ])
  end
end

ActiveJob::Base.logger = nil
[:en, :"fr-CA", :en].each do |locale|
  I18n.with_locale(locale) { [1, 2].each { |n| Report.perform_later(n) } }
end
I18n.with_locale(:ja) do
  Report.queue_adapter.enqueued_jobs.each do |job|
    ActiveJob::Base.execute(job)
    raise "worker locale leaked" unless I18n.locale == :ja
  end
end
