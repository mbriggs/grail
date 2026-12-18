require "test_helper"

class GrailAccountMailTest < ActionMailer::TestCase
  test "a queued verification keeps the original join code after rotation" do
    account = accounts(:signal)
    original = account.join_code
    UsersMailer.email_verification("new@example.org", original).deliver_later
    account.reset_join_code
    refute_equal original, account.reload.join_code
    perform_enqueued_jobs(only: ActionMailer::MailDeliveryJob)

    email = ActionMailer::Base.deliveries.fetch(0)
    assert_includes email.text_part.decoded, "/join/#{original}?verification_token="
    refute_includes email.text_part.decoded, "/join/#{account.join_code}"
  end

  test "a member's sign-in link preserves a plus address and the greeting uses the first name" do
    david = users(:david)
    david.update!(email_address: "ada+chat@example.org", name: "A&B Lovelace")
    email = UsersMailer.existing_account(david)
    html = Nokogiri::HTML(email.html_part.decoded)
    assert_equal "Hi A&B,", html.at_css(".mail-text").text.strip
    assert_includes email.text_part.decoded, "Hi A&B,"
    link = html.at_css(".mail-button a")["href"]
    assert_includes email.text_part.decoded, link
    assert_equal david.email_address, Rack::Utils.parse_query(URI.parse(link).query)["email_address"]
  end

  test "account mail uses the current name and small logo in its HTML layout" do
    david = users(:david)
    PasswordsMailer.reset(david).deliver_later
    UsersMailer.existing_account(david).deliver_later
    UsersMailer.email_verification("new@example.org", accounts(:signal).join_code).deliver_later
    Current.account.update!(name: "Team & Co")
    perform_enqueued_jobs(only: ActionMailer::MailDeliveryJob)

    assert_equal 3, ActionMailer::Base.deliveries.size
    ActionMailer::Base.deliveries.each do |email|
      html = Nokogiri::HTML(email.html_part.decoded)
      assert_equal "Team & Co", html.at_css(".mail-name").text.strip
      assert_match %r{/account/logo.*size=small}, html.at_css(".mail-panel img")["src"]
      assert_includes html.at_css("style").text, "prefers-color-scheme: dark"
      assert_includes email.text_part.decoded, html.at_css(".mail-button a")["href"]
    end
  end

  test "queued user mail follows the user but a join link follows the requested address" do
    david = users(:david)
    address = "new@example.org"

    PasswordsMailer.reset(david).deliver_later
    UsersMailer.existing_account(david).deliver_later
    UsersMailer.email_verification(address, accounts(:signal).join_code).deliver_later

    david.update!(email_address: address)
    perform_enqueued_jobs(only: ActionMailer::MailDeliveryJob)

    delivered = ActionMailer::Base.deliveries
    assert_equal 3, delivered.size
    assert_equal [ [ address ] ] * 3, delivered.map(&:to)
    assert_includes delivered.map(&:subject), "Finish joining #{accounts(:signal).name}"
  end
end
