require "application_system_test_case"

class GrailUploadTest < ApplicationSystemTestCase
  test "selected images preview locally in filename order and can be removed individually" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    input = find("input[type=file][data-action~='composer#filePicked']", visible: :all)
    input.set(%w[moon.jpg black_hole.jpg].map { file_fixture(it).to_s })
    assert_selector ".composer__file img[src^='blob:']", count: 2
    assert_equal %w[black_hole.jpg moon.jpg], all(".composer__file-caption").map { it.text.delete(" \n") }
    find(".composer__file", text: "black_hole").click
    assert_selector ".composer__file", count: 1
    assert_selector ".composer__file", text: "moon"
  end
end
