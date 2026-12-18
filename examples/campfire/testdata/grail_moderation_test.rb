require "test_helper"

class GrailModerationTest < ActionDispatch::IntegrationTest
  test "delayed cleanup also deletes messages sent after the ban was lifted" do
    sign_in :david
    user = users(:kevin)
    room = rooms(:hq)
    user.messages.create!(room: room, body: "Before", client_message_id: "before-ban")

    assert_enqueued_with(job: RemoveBannedContentJob, args: [ user ]) do
      post user_ban_url(user)
    end
    delete user_ban_url(user)
    assert user.reload.active?
    reset!
    sign_in :kevin
    post room_messages_url(room, format: :turbo_stream), params: { message: { body: "After", client_message_id: "after-ban" } }
    assert_response :success
    assert_equal 2, user.messages.where(client_message_id: %w[before-ban after-ban]).count

    perform_enqueued_jobs only: RemoveBannedContentJob
    assert_empty user.messages.reload
  end

  test "member access is denied before target lookup and form validation" do
    sign_in :kevin

    post user_ban_url("missing")
    assert_response :forbidden
    delete user_ban_url("missing")
    assert_response :forbidden
    delete account_user_url("missing")
    assert_response :forbidden
    patch account_user_url(users(:david))
    assert_response :forbidden
    patch account_url
    assert_response :forbidden
  end
end
