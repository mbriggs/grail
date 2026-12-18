require "test_helper"

class GrailSearchTest < ActionDispatch::IntegrationTest
  test "nested lists and captions replace the indexed text on edit" do
    messages = rooms(:designers).messages
    body = "<section><blockquote><p>Plan <b>ahead</b></p></blockquote><ol><li>Review<ul><li>Ship</li></ul></li></ol></section>"
    message = messages.create!(creator: users(:david), body: body)
    assert_equal "“Plan ahead”\n\n1. Review\n  • Ship", message.reload.plain_text_body
    assert_includes messages.search("plan ship"), message
    message.update!(body: "<figure><figcaption>Delivered</figcaption></figure>")
    assert_equal "[Delivered]", message.reload.plain_text_body
    assert_not_includes messages.search("plan ship"), message
    assert_includes messages.search("delivered"), message
  end

  test "blank terms are recorded without running a message search" do
    sign_in :david
    delete clear_searches_url
    ["!!!", " ", "", "。。。"].each do |raw|
      query = " " * raw.length
      post searches_url, params: { q: raw }
      assert_redirected_to searches_url(q: query)
      follow_redirect!
      assert_response :success
      assert_equal query, css_select("input[role=searchbox]").first["value"]
      assert_select ".searches__query", count: 0
      assert_select ".message", count: 0
    end
    assert_equal ["   ", "", " "], users(:david).searches.ordered.pluck(:query)
  end

  test "long Unicode searches survive the form, redirect and recent history" do
    sign_in :david
    query = "é" * 512 + "x"
    post searches_url, params: { q: query }
    assert_redirected_to searches_url(q: query)
    follow_redirect!
    assert_response :success
    assert_equal query, css_select("input[role=searchbox]").first["value"]
    assert_equal query, users(:david).searches.ordered.first.query
  end

  test "direct search links preserve input and show only searchable terms in the heading" do
    sign_in :david
    { "salt—AND" => "salt AND", "!?" => nil, 'a ?&+#"</h2>' => "a        h2 " }.each do |raw, heading|
      get searches_url, params: { q: raw }
      assert_response :success
      assert_select "a.searches__reset[href=?]", searches_path
      assert_select "input[role=searchbox]" do |fields|
        assert_equal raw, fields.first["value"]
      end
      if heading
        assert_equal "“#{heading}”", css_select(".searches__query span").first.text
      else
        assert_select ".searches__query", count: 0
      end
    end
  end
end
