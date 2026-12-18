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

  test "long filenames keep their extension visible" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    Dir.mktmpdir do |dir|
      files = %w[csv pdf].map do |ext|
        path = File.join(dir, "Quarterly report for international accounts.final.#{ext}")
        File.write(path, "draft")
        path
      end
      find("input[type=file][data-action~='composer#filePicked']", visible: :all).set(files)
    end
    assert_selector ".composer__file-caption", count: 2
    all(".composer__file-caption").zip(%w[csv pdf]).each do |caption, ext|
      assert_equal ext, caption.find("span:last-child").text
      assert caption.evaluate_script("this.firstElementChild.scrollWidth > this.firstElementChild.clientWidth")
      assert caption.evaluate_script("this.lastElementChild.getBoundingClientRect().right <= this.getBoundingClientRect().right + 1")
    end
  end
end
