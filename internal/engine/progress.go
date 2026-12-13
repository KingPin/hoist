package engine

import "time"

// Progress contains no raw labels or authentication data. Callbacks may run concurrently.
type Progress struct {
	Stage, Target, Image string
	Services, Replicas   int
	Elapsed              time.Duration
}

func (r *Result) begin(stage string) func() {
	start := time.Now()
	e := Progress{Stage: stage, Target: r.Target(), Image: r.Service.Image, Replicas: len(r.Service.Replicas)}
	if r.progress != nil {
		r.progress(e)
	}
	return func() {
		e.Elapsed = max(time.Nanosecond, time.Since(start))
		r.Duration += e.Elapsed
		if r.progress != nil {
			r.progress(e)
		}
	}
}
