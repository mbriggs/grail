require "application_system_test_case"

class GrailModerationBrowserTest < ApplicationSystemTestCase
  test "banning a member stops automatic reconnects" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    users(:jz).ban
    assert_disconnected
  end

  test "removing a member disconnects the room and rejects a pending send" do
    sign_in "jz@37signals.com"
    join_room rooms(:designers)
    page.execute_script <<~JS
      {
        const fetch = window.fetch
        window.fetch = (resource, options = {}) => {
          if (!options.body?.get?.("message[body]")) return fetch(resource, options)
          return new Promise(resolve => {
            window.resumePost = () => resolve(fetch(resource, options))
            document.body.dataset.postHeld = "true"
          })
        }
      }
    JS
    type_in_composer "In transit"
    press_in_composer :enter
    assert_selector "body[data-post-held] [data-pending-message]", text: "In transit"
    member = users(:jz)
    assert_no_difference -> { member.messages.count } do
      member.deactivate
      assert_disconnected
      page.execute_script("window.resumePost()")
      assert_current_path new_session_path
    end
  end

  private
    def assert_disconnected
      assert_no_selector "turbo-cable-stream-source[connected]", visible: false, wait: 10
      with_cable_connection("window.reconnecting = connection.monitor.isRunning()")
      assert_equal false, page.evaluate_script("window.reconnecting")
    end
end
