package runtime

import "time"

// Each runtime owns its monitor schedule. A watcher captures a value copy, so
// configuring a test runtime cannot change another runtime's active monitors.
type jobWatchPolicy struct {
	checkEvery    time.Duration
	progressEvery time.Duration
	stallAfter    time.Duration
	stuckAfter    time.Duration
}

func defaultJobWatchPolicy() jobWatchPolicy {
	return jobWatchPolicy{checkEvery: 30 * time.Second, progressEvery: time.Hour, stallAfter: 10 * time.Minute, stuckAfter: 30 * time.Minute}
}

const (
	noticeProgress = "job_progress"
	noticeStalled  = "job_stalled"
	noticeStuck    = "job_stuck"
)

// logWatch decides which notice a job is due from the size of its log. It
// holds no timer: the caller feeds it the clock and the size.
//
//	stage 0  printing, or quiet for less than the stall threshold
//	stage 1  stall notice sent; a second one is due at the stuck threshold
//	stage 2  presumed-stuck notice sent; nothing more until it prints again
//
// Any new output sends it back to stage 0, so a job that wakes up gets the
// full silent window again.
type logWatch struct {
	policy   jobWatchPolicy
	size     int64
	grewAt   time.Time
	noticeAt time.Time
	stage    int
}

func newLogWatch(now time.Time, size int64, policy jobWatchPolicy) *logWatch {
	return &logWatch{policy: policy, size: size, grewAt: now, noticeAt: now}
}

// step records the log's size at now and returns the notice that is due, or
// the empty string. It also reports how long the log has been silent.
func (w *logWatch) step(now time.Time, size int64) (kind string, silent time.Duration) {
	if size > w.size {
		w.grewAt, w.stage = now, 0
	}
	w.size = size
	silent = now.Sub(w.grewAt)
	switch {
	case w.stage == 0 && silent >= w.policy.stallAfter:
		w.stage, w.noticeAt = 1, now
		return noticeStalled, silent
	case w.stage == 1 && silent >= w.policy.stuckAfter:
		w.stage, w.noticeAt = 2, now
		return noticeStuck, silent
	case w.stage == 0 && now.Sub(w.noticeAt) >= w.policy.progressEvery:
		w.noticeAt = now
		return noticeProgress, silent
	}
	return "", silent
}
