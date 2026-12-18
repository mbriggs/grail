require "test_helper"

class GrailVariantRepairTest < ActiveSupport::TestCase
  include ActionDispatch::TestProcess

  test "recover missing thumbnails and remove oversized portraits" do
    post = rooms(:hq).messages.create!(creator: users(:david), client_message_id: "repair",
      attachment: fixture_file_upload("moon.jpg", "image/jpeg"))
    person = users(:kevin)
    person.avatar.attach(fixture_file_upload("moon.jpg", "image/jpeg"))
    assert person.avatar.attached?
    refute post.attachment.representation(:thumb).processed?
    stub_const(PixelLimit, :MAX_PIXELS, 1) do
      load Rails.root.join("script/admin/generate-missing-variants")
      refute post.reload.attachment.representation(:thumb).processed?
      load Rails.root.join("script/admin/prune-oversized-images")
      refute person.reload.avatar.attached?
      assert post.reload.attachment.attached?
    end
    load Rails.root.join("script/admin/generate-missing-variants")
    assert post.reload.attachment.representation(:thumb).processed?
  end
end
