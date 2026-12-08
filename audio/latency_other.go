//go:build !windows

package audio

import "time"

// playbackAhead is LatencyPlayback's: 250 ms, to play on while macOS keeps
// the app waiting, as it does while its appearance changes.
const playbackAhead = 250 * time.Millisecond

// audioThread does nothing where no scheduler takes audio threads first.
func audioThread() {}
