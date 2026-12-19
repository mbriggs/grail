require "models/import/slack_test"

class Import::SlackTest
  test "former members distinguish imported direct rooms but do not join private channels" do
    import = import_slack_export do |path, content|
      if path == "dms.json"
        JSON.generate([
          { id: "D01", members: %w[U01 U03] },
          { id: "D02", members: %w[U03 U01] },
          { id: "D03", members: %w[U01] }
        ])
      else
        content
      end
    end
    assert import.completed?
    former = User.find_by!(name: "Otto Berg")
    assert former.deactivated?
    pair = Import::Origin.record_for("slack/room/D01")
    assert_equal [ users(:jason), former ].sort, pair.users.sort
    assert_equal pair, Import::Origin.record_for("slack/room/D02")
    assert_not_equal pair, Import::Origin.record_for("slack/room/D03")
    assert_not_includes Rooms::Closed.find_by!(name: "leadership").users, former
  end
end
