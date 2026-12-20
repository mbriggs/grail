package media

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"math"
	"strconv"
)

// WebM stores the duration on the container. Prefer the first audio
// stream's duration when both are present, since other tracks can be longer.
func audio(ctx context.Context, path string) (Result, error) {
	var buf bytes.Buffer
	if err := run(ctx, "ffprobe", path, &buf, 64<<10, "-select_streams", "a:0", "-show_entries", "stream=duration:format=duration", "-of", "json"); err != nil {
		return Result{}, err
	}
	type track struct {
		Duration string `json:"duration"`
	}
	var probe struct {
		Format  track   `json:"format"`
		Streams []track `json:"streams"`
	}
	if json.Unmarshal(buf.Bytes(), &probe) != nil || len(probe.Streams) == 0 {
		return Result{}, ErrMedia
	}
	for _, value := range []string{probe.Streams[0].Duration, probe.Format.Duration} {
		seconds, err := strconv.ParseFloat(value, 64)
		if err == nil && seconds > 0 && !math.IsInf(seconds, 0) {
			return Result{Duration: seconds}, nil
		}
	}
	return Result{}, ErrMedia
}
