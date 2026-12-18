require "test_helper"

class GrailRoomsTest < ActionDispatch::IntegrationTest
  test "room access changes and direct room identity" do
    sign_in :david
    steps = []
    capture = lambda do
      path = response.location && URI(response.location).path
      steps << [response.status, path.to_s.sub(%r{^/rooms/\d+$}, "/rooms/:id")]
    end
    post rooms_closeds_url, params: {room: {name: "Team"}, user_ids: [users(:david).id]}
    capture.call
    shared = Room.last
    patch rooms_open_url(shared), params: {room: {name: "Team"}}
    capture.call
    assert Room.find(shared.id).open?
    patch rooms_closed_url(shared), params: {room: {name: "Team"}, user_ids: [users(:jz).id]}
    capture.call
    get room_url(shared)
    capture.call
    post rooms_directs_url, params: {user_ids: [users(:jz).id]}
    capture.call
    direct = Room.find(URI(response.location).path.split("/").last)
    sign_in :jz
    post rooms_directs_url, params: {user_ids: [users(:david).id, users(:david).id]}
    capture.call
    assert_redirected_to room_url(direct)
    patch rooms_open_url(direct), params: {room: {name: "Public"}}
    capture.call
    delete rooms_direct_url(shared)
    capture.call
    assert shared.reload.closed?
    result = {steps: steps, involvement: direct.memberships.order(:id).pluck(:involvement), private: direct.reload.direct?}
    File.write(ENV.fetch("GRAIL_ROOMS_TRACE"), JSON.pretty_generate(result) + "\n")
  end
end
