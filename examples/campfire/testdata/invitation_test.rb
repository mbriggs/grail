# Run in the reference app's test/integration directory with its standard fixtures.
require "test_helper"

class GrailInvitationTest < ActionDispatch::IntegrationTest
  test "joining grants only open rooms and no administrator privileges" do
    account = accounts(:signal)
    steps = []
    capture = lambda do
      location = response.location && URI(response.location).path
      steps << [response.status, location.to_s.gsub(account.join_code, ":code")]
    end
    get join_url("invalid")
    capture.call
    get join_url(account.join_code)
    capture.call
    post join_url(account.join_code), params: {user: {name: "Bea", email_address: "bea@example.org", password: "secret123456", role: "administrator"}}
    capture.call
    user = Session.find_by!(token: parsed_cookies.signed[:session_token]).user
    assert user.member?
    assert_equal Rooms::Open.order(:name).pluck(:name), user.rooms.order(:name).pluck(:name)
    get join_url(account.join_code)
    capture.call
    post account_join_code_url
    capture.call
    delete session_url
    capture.call
    post join_url(account.join_code), params: {user: {name: "Bea", email_address: "bea@example.org", password: "secret123456"}}
    capture.call
    account.update!(settings: {verify_email_addresses: true})
    get join_url(account.join_code)
    capture.call
    get join_email_verification_url(account.join_code)
    capture.call
    post join_email_verification_url(account.join_code), params: {email_address: "new@example.org"}
    capture.call
    result = {steps: steps, role: user.role, rooms: user.rooms.order(:name).pluck(:name)}
    File.write(ENV.fetch("GRAIL_INVITATION_TRACE"), JSON.pretty_generate(result) + "\n")
  end
end
