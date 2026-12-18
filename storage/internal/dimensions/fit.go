// Package dimensions shares thumbnail sizing across image decoders.
package dimensions

// Fit scales positive image dimensions down to a bounding box.
func Fit(w, h, width, height int) (int, int) {
	// Clamp to decoded dimensions first so products fit even a 32-bit int.
	width, height = min(w, width), min(h, height)
	if width*h <= height*w {
		height = max(1, (width*h+w/2)/w)
	} else {
		width = max(1, (height*w+h/2)/h)
	}
	return width, height
}
