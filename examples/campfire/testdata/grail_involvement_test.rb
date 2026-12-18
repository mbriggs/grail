require "application_system_test_case"

class GrailInvolvementTest < ApplicationSystemTestCase
  test "shared and direct bells cycle with native form submissions" do
    sign_in "david@37signals.com"
    browser = page.driver.browser
    browser.execute_cdp "Emulation.setScriptExecutionDisabled", value: true
    {
      david_watercooler: %w[everything nothing invisible mentions everything],
      david_david_and_kevin: %w[everything nothing everything]
    }.each do |fixture, modes|
      membership = memberships(fixture)
      path = room_involvement_path(membership.room)
      visit path
      modes.each_cons(2) do |before, after|
        find("turbo-frame button.#{before}").click
        assert_selector "turbo-frame button.#{after}"
        assert_current_path path
        assert_equal after, membership.reload.involvement
      end
    end
  ensure
    page.driver.browser.execute_cdp "Emulation.setScriptExecutionDisabled", value: false
  end
end
