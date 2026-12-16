package chat

import (
	"context"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/record"
)

const Unavailable = "[unavailable]"

// Inline belongs to a single authorized room and one lookup snapshot.
// The same signed identifier can be unavailable in a different room.
type Inline struct {
	Labels   map[string]string
	Mentions []int64
	Previews map[string]int64 // File GlobalID to source message in this room.
}

func inlineKey(gid string) (string, int64) {
	path, local := strings.CutPrefix(gid, "gid://campfire/")
	kind, raw, _ := strings.Cut(path, "/")
	id, err := strconv.ParseInt(raw, 10, 64)
	if !local || (kind != "User" && kind != "CustomEmoji") || err != nil || id <= 0 || strconv.FormatInt(id, 10) != raw {
		return "", 0
	}
	return kind, id
}

// ResolveInline looks up just the requested room and target pairs, even
// when search results span rooms. Repeated slots keep their positions in
// the documents but contribute only one notification candidate per room.
func ResolveInline(ctx context.Context, db record.DB, refs map[int64][]string) (map[int64]Inline, error) {
	return resolveInline(ctx, db, refs, false)
}

func resolveInline(ctx context.Context, db record.DB, refs map[int64][]string, writing bool) (map[int64]Inline, error) {
	var rooms, users, emojiRooms, emoji, fileRooms []int64
	var files []pgtype.UUID
	for room, ids := range refs {
		seen := map[string]bool{}
		for _, gid := range ids {
			if seen[gid] {
				continue
			}
			seen[gid] = true
			if raw, ok := strings.CutPrefix(gid, "gid://campfire/MessageFile/"); ok {
				var file pgtype.UUID
				if file.Scan(raw) == nil && file.String() == raw {
					fileRooms = append(fileRooms, room)
					files = append(files, file)
				}
				continue
			}
			kind, id := inlineKey(gid)
			switch kind {
			case "User":
				rooms = append(rooms, room)
				users = append(users, id)
			case "CustomEmoji":
				emojiRooms = append(emojiRooms, room)
				emoji = append(emoji, id)
			}
		}
	}
	if len(users)+len(emoji)+len(files) == 0 {
		return nil, nil
	}
	// Room edits serialize membership changes. Emoji deletion has no room
	// lock, so hold each referenced image through commit in stable order.
	icons := "custom_emojis"
	if writing {
		icons = "(SELECT id,name FROM custom_emojis WHERE id=ANY($4) ORDER BY id FOR KEY SHARE)"
	}
	rows, err := db.Query(ctx, `SELECT m.room_id,'gid://campfire/User/'||u.id,'@'||u.name,0::bigint
 FROM unnest($1::bigint[],$2::bigint[]) AS r(room_id,user_id)
 JOIN memberships m USING(room_id,user_id) JOIN users u ON u.id=m.user_id
 WHERE u.status='active'
 UNION ALL SELECT r.room_id,'gid://campfire/CustomEmoji/'||e.id,':'||e.name||':',0
 FROM unnest($3::bigint[],$4::bigint[]) AS r(room_id,emoji_id)
 JOIN `+icons+` e ON e.id=r.emoji_id
 UNION ALL SELECT m.room_id,'gid://campfire/MessageFile/'||f.file_id,'['||m.filename||']',
 CASE WHEN m.has_preview THEN m.id ELSE 0 END
 FROM unnest($5::bigint[],$6::uuid[]) AS r(room_id,file_id)
 JOIN message_files f USING(file_id) JOIN messages m ON m.id=f.message_id AND m.room_id=r.room_id`, rooms, users, emojiRooms, emoji, fileRooms, files)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[int64]Inline{}
	for rows.Next() {
		var room, preview int64
		var gid, label string
		if err := rows.Scan(&room, &gid, &label, &preview); err != nil {
			return nil, err
		}
		entry := result[room]
		if entry.Labels == nil {
			entry.Labels = map[string]string{}
		}
		entry.Labels[gid] = label
		if preview != 0 {
			if entry.Previews == nil {
				entry.Previews = map[string]int64{}
			}
			entry.Previews[gid] = preview
		}
		result[room] = entry
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, id := range users {
		entry := result[rooms[i]]
		if entry.Labels["gid://campfire/User/"+strconv.FormatInt(id, 10)] != "" {
			entry.Mentions = append(entry.Mentions, id)
			result[rooms[i]] = entry
		}
	}
	return result, nil
}
