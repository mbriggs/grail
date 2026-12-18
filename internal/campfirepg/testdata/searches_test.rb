require "test_helper"

class GrailSearchesTest < ActionDispatch::IntegrationTest
  test "search reachability and recent terms" do
    sign_in :david
    user = users(:david)
    room = rooms(:designers)
    room.messages.create! body: "Hickory and walnut", creator: user, client_message_id: "search-trace"
    delete clear_searches_url
    assert_response :redirect

    hits = -> {
      get searches_url(q: "hickory AND")
      assert_response :success
      css_select(".message").count { |message| message.text.include?("Hickory and walnut") }
    }
    before = hits.call
    (1..12).to_a.push(5).each do |number|
      post searches_url, params: { q: "term-#{number}" }
      assert_response :redirect
    end
    history = user.searches.ordered.pluck(:query)
    delete clear_searches_url
    assert_response :redirect
    room.memberships.find_by!(user: user).destroy!
    result = { before: before, history: history, remaining: user.searches.count, after: hits.call }
    File.write(ENV.fetch("GRAIL_SEARCHES_TRACE"), JSON.pretty_generate(result) + "\n")
  end
end
