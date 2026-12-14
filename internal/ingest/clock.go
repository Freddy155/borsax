package ingest

import "time"

// InSession is the EGX cash session: Sunday–Thursday 10:00–14:30 in loc.
func InSession(now time.Time, loc *time.Location) bool {
	if loc == nil {
		loc = time.UTC
	}
	t := now.In(loc)
	switch t.Weekday() {
	case time.Friday, time.Saturday:
		return false
	}
	min := t.Hour()*60 + t.Minute()
	return min >= 10*60 && min < 14*60+30
}

func feedStale(connected bool, last, now time.Time, after time.Duration, loc *time.Location) bool {
	if !InSession(now, loc) {
		return false
	}
	if !connected || last.IsZero() {
		return true
	}
	if after <= 0 {
		after = 30 * time.Second
	}
	return now.Sub(last) > after
}
