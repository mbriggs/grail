# Copy this file into test/integration in a disposable Campfire checkout.
require "test_helper"

class GrailReferenceTest < ActionDispatch::IntegrationTest
  test "fresh install through first room and sign in" do
    Account.destroy_all
    User.destroy_all
    Room.destroy_all
    steps = []
    capture = lambda do
      location = response.location && URI(response.location).path
      steps << [response.status, location.to_s.sub(%r{^/rooms/\d+$}, "/rooms/:id")]
    end

    get root_url
    capture.call
    get new_session_url
    capture.call
    get first_run_url
    capture.call

    credentials = { email_address: "ada@example.org", password: "secret123456" }
    post first_run_url, params: { user: credentials.merge(name: "Ada") }
    capture.call
    assert parsed_cookies.signed[:session_token]
    get root_url
    capture.call
    get room_url(Room.first)
    capture.call
    delete session_url
    capture.call
    post session_url, params: credentials.merge(password: "wrong")
    capture.call
    post session_url, params: credentials
    capture.call
    result = {
      steps: steps, account: Account.first.name, role: User.first.role,
      room: Room.first.name, open: Room.first.open?, involvement: Membership.first.involvement
    }
    File.write(ENV.fetch("GRAIL_TRACE"), JSON.pretty_generate(result) + "\n")
  end
end
