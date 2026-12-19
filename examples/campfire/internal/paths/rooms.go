// Package paths builds Campfire links shared by HTTP handlers and background jobs.
package paths

import "strconv"

const Rooms = "rooms"
const Messages = "messages"
const BoostParent = "messages"
const Boosts = "boosts"

func Room(id int64) string { return "/" + Rooms + "/" + strconv.FormatInt(id, 10) }

func AtMessage(room, message int64) string {
	return Room(room) + "/@" + strconv.FormatInt(message, 10)
}

// BotMessages accepts a bot key or "bot" for bearer authentication.
func BotMessages(room int64, key string) string {
	return Room(room) + "/" + key + "/" + Messages
}

const Searches = "searches"
