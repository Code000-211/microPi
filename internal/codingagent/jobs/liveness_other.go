//go:build !linux

package jobs

// µPi: non-Linux fallback stub for process-tree liveness sampling.
func SampleProcessTree(_ int) (ActivitySample, bool) {
	return ActivitySample{}, false
}
