require "test_helper"

class GrailSearchTest < ActionDispatch::IntegrationTest
  test "only the search page filters messages by q" do
    sign_in :david
    room = rooms(:designers)
    %w[Walnutprobe Hickoryprobe].each do |word|
      room.messages.create!(creator: users(:david), body: word)
    end
    [room_url(room), room_messages_url(room), searches_url].each do |path|
      get path, params: { q: "Walnutprobe" }
      assert_response :success
      messages = css_select(".message__body").map(&:text).join
      assert_includes messages, "Walnutprobe"
      assert_equal path != searches_url, messages.include?("Hickoryprobe"), path
    end
  end

  test "the room directory keeps its scope and explicit format on page two" do
    sign_in :david
    room = rooms(:designers)
    ids = 24.times.map do |i|
      user = User.create!(name: "Straße", email_address: "page#{i}@example.org", password: "secret123456")
      room.memberships.create!(user: user) unless i == 23
      user.update!(status: :banned) if i == 22
      user.id
    end
    headers = { "Accept" => "text/html" }
    get autocompletable_users_url(format: :json, room_id: room.id, filter: "STRASSE"), headers: headers
    assert_response :success
    assert_equal "22", response.headers["X-Total-Count"]
    first = response.parsed_body.pluck("value")
    assert_equal 20, first.size
    link = URI.parse(response.headers.fetch("Link")[/<([^>]+)>/, 1])
    assert_equal "/autocompletable/users.json", link.path
    assert_equal({ "room_id" => room.id.to_s, "filter" => "STRASSE", "page" => "2" }, Rack::Utils.parse_query(link.query))
    get link.request_uri, headers: headers
    assert_equal ids.first(22).sort, (first + response.parsed_body.pluck("value")).sort
    assert_nil response.headers["Link"]
  end

  test "replacing a file indexes its new name only when the caption is absent" do
    sign_in :david
    room = rooms(:designers)
    messages = [nil, "<div>&nbsp;</div>", "Orbit", "moon.jpg"].map do |caption|
      message = room.messages.create!(creator: users(:david), body: caption, attachment: fixture_file_upload("moon.jpg", "image/jpeg"))
      patch room_message_url(room, message), params: { message: { attachment: fixture_file_upload("pixel.bmp", "image/bmp") } }
      assert_redirected_to room_message_url(room, message)
      message
    end
    scope = room.messages.where(id: messages.map(&:id))
    assert_equal [messages.last], scope.search("moon")
    assert_equal messages.first(2), scope.search("pixel")
    assert_equal [messages[2]], scope.search("orbit")
  end

  test "direct search cards name the room and show the author's bio" do
    sign_in :david
    users(:david).update!(bio: "Tools & support")
    post rooms_directs_url, params: { user_ids: [users(:jz).id] }
    room = Room.last
    assert_redirected_to room_url(room)
    users(:jz).update!(bio: "On call")
    mention = %(<action-text-attachment sgid="#{users(:jz).attachable_sgid}"></action-text-attachment>)
    message = room.messages.create!(creator: users(:david), body: "Uniqueagenda #{mention}")
    message.boosts.create!(booster: users(:jz), content: "Hi")
    get searches_url(q: "Uniqueagenda")
    assert_response :success
    assert_select ".message__author[title=?]", "David – Tools & support"
    assert_select ".message__avatar a[title=?]", "David – Tools & support"
    assert_select ".boost__avatar a[title=?]", "JZ – On call"
    assert_select ".mention a[title=?]", "JZ – On call"
    assert_equal ["David", "JZ"], css_select(".message__room a").first.text.split(" and ").sort
  end

  test "blank autocomplete terms show the directory and preserve nonblank spaces" do
    sign_in :david
    get autocompletable_users_url(format: :json)
    ids = response.parsed_body.pluck("value")
    assert_includes ids, users(:david).id
    get autocompletable_users_url(format: :json), params: { filter: " ", query: "\u00a0\t" }
    assert_equal ids, response.parsed_body.pluck("value")
    get autocompletable_users_url, params: { query: "\u00a0" }
    assert_select "lexxy-prompt-item[search=David]"
    get autocompletable_users_url(format: :json), params: { query: " David " }
    assert_empty response.parsed_body
  end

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
