require "test_helper"

class GrailAccountMailTest < ActionMailer::TestCase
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
