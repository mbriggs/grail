require "test_helper"

class GrailSearchTest < ActionDispatch::IntegrationTest
  test "direct search links preserve input and show only searchable terms in the heading" do
    sign_in :david
    { "salt—AND" => "salt AND", "!?" => nil }.each do |raw, heading|
      get searches_url, params: { q: raw }
      assert_response :success
      assert_select "input[role=searchbox]" do |fields|
        assert_equal raw, fields.first["value"]
      end
      if heading
        assert_select ".searches__query span", text: "“#{heading}”"
      else
        assert_select ".searches__query", count: 0
      end
    end
  end
end
