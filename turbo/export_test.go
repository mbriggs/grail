package turbo

import "time"

// SetHeartbeat shortens the time between checks. Call it before serving.
func (s *Streams[V]) SetHeartbeat(d time.Duration) { s.server.Heartbeat = d }
