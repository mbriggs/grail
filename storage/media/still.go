package media

// StillImage reports whether Prepare handles this image type in a worker.
// Use storage.Thumbnail for PNG, JPEG, GIF and WebP.
func StillImage(kind string) bool {
	return stillInput(kind) != nil
}

// Force both the container and decoder. A failing image must never fall
// through to video probing or select a different installed image codec.
func stillInput(kind string) []string {
	switch kind {
	case "image/tiff":
		return []string{"-f", "tiff_pipe", "-codec_whitelist", "tiff"}
	case "image/avif":
		return []string{"-f", "mov", "-codec_whitelist", "av1,libdav1d,libaom-av1"}
	case "image/heic":
		return []string{"-f", "mov", "-codec_whitelist", "hevc"}
	}
	return nil
}
