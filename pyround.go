package voqalize

import "time"

// roundMs is d rounded to whole milliseconds as Python's round() rounds
// (elapsed seconds × 1000): to the nearest, a tie to the even one (2.5 ms is
// 2 ms, 3.5 ms is 4 ms). time.Duration.Round sends ties away from zero.
func roundMs(d time.Duration) time.Duration {
	q, r := d/time.Millisecond, d%time.Millisecond
	if r < 0 {
		q, r = q-1, r+time.Millisecond
	}
	if r > time.Millisecond/2 || r == time.Millisecond/2 && q%2 != 0 {
		q++
	}
	return q * time.Millisecond
}
