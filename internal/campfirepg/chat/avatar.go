package chat

import "github.com/mbriggs/grail/storage"

// Campfire serves the 512px avatar variant. Only persist its PNG bytes.
func avatarPNG(data []byte) []byte {
	return storage.Thumbnail(data, 512, 512)
}
