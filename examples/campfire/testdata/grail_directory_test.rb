require "test_helper"

class GrailDirectoryTest < ActionDispatch::IntegrationTest
  setup do
    sign_in :david
  end

  test "settings keeps administrators on a deep link but a continuation omits them" do
    User.insert_all 501.times.map { |i| { name: "Visitor %04d" % i, email_address: "visitor#{i}@example.org" } }
    get edit_account_url(page: 2)
    assert_response :ok
    names = css_select("turbo-frame#account_users strong").map(&:text)
    assert_includes names, "David"
    assert_includes names, "Visitor 0500"
    refute_includes names, "Visitor 0000"

    get account_users_url(page: 2, format: :turbo_stream)
    assert_response :ok
    assert_includes response.body, "<strong>Visitor 0500</strong>"
    refute_includes response.body, "<strong>David</strong>"
  end

  test "percent and underscore are wildcards in the user directory" do
    users(:david).update!(name: "Ada_100%")
    users(:jason).update!(name: "AdaX100Y")
    ["Ada_", "100%", "Ada_100%"].each do |term|
      get autocompletable_users_url(format: :json), params: { query: term }
      assert_response :ok
      assert_equal ["Ada_100%", "AdaX100Y"], response.parsed_body.pluck("name")
    end
  end

  test "a folded search carries its filter to page two" do
    22.times do |i|
      User.create!(name: "Straße #{i}", email_address: "person#{i}@example.com", password: "secret123456")
    end
    get autocompletable_users_url(format: :json), params: { query: "ignored", filter: "STRASSE" }
    assert_response :ok
    assert_equal "22", response.headers["X-Total-Count"]
    assert_equal 20, response.parsed_body.size
    assert_equal %(<http://www.example.com/autocompletable/users.json?filter=STRASSE&page=2&query=ignored>; rel="next"), response.headers["Link"]
    ids = response.parsed_body.pluck("value")
    get response.headers["Link"][/<([^>]+)>/, 1]
    assert_equal 2, response.parsed_body.size
    assert_equal 22, (ids + response.parsed_body.pluck("value")).uniq.size
    assert_nil response.headers["Link"]

    # A stale link can outlive the records on its page. Geared Pagination
    # 1.2 still advertises another page here. Grail stops on the empty page.
    get autocompletable_users_url(format: :json), params: { filter: "STRASSE", page: 3 }
    assert_response :ok
    assert_equal "22", response.headers["X-Total-Count"]
    assert_equal [], response.parsed_body
  end
end
