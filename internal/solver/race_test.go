package solver

import (
	"sync"
	"testing"
)

// The engine is stateful; the HTTP layer serialises it, but the Trimmer's
// read-only helpers must still be safe when called concurrently from the
// field endpoint and the poller.
func TestConcurrentReads(t *testing.T) {
	tr, _ := NewTrimmer()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			switch i % 3 {
			case 0:
				tr.Sigma()
			case 1:
				_ = tr.MaxR()
			case 2:
				_ = tr.GridEval(32, 0.12, 0.8)
			}
		}(i)
	}
	wg.Wait()
}
