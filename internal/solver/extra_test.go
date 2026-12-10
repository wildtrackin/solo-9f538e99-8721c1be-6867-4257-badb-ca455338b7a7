package solver

import (
	"math"
	"testing"
	"time"
)

// NewGrid rejects bad resolutions and accepts the two used by the console.
func TestGridConstruction(t *testing.T) {
	for _, bad := range []int{0, -8, 7, 9, 100} {
		if _, err := NewGrid(bad); err == nil {
			t.Errorf("NewGrid(%d) should fail", bad)
		}
	}
	for _, n := range []int{8, 32, 64} {
		g, err := NewGrid(n)
		if err != nil {
			t.Fatalf("NewGrid(%d): %v", n, err)
		}
		// every band is a whole number of cells
		count1, count2 := 0, 0
		for _, m := range g.mask {
			if m == 1 {
				count1++
			} else if m == 2 {
				count2++
			}
		}
		// band 1 spans 1/8 in x and 3/4 in y; band 2 spans 1/8 in x and 3/4 in y
		want1 := (n / 8) * (n * 3 / 4)
		want2 := (n / 8) * (n * 3 / 4)
		if count1 != want1 || count2 != want2 {
			t.Errorf("N=%d band cells (%d,%d), want (%d,%d)", n, count1, count2, want1, want2)
		}
	}
	if _, err := NewGrid(4096); err == nil {
		t.Error("oversized grid should be rejected")
	}
}

// R must decrease strictly as either band conductivity decreases.
func TestMonotonicResistance(t *testing.T) {
	g, _ := NewGrid(64)
	prev := math.Inf(-1)
	for s := 1.0; s >= 0.05-1e-12; s -= 0.05 {
		r, _ := g.SolveR(0.4, s)
		if !(r > prev) {
			t.Fatalf("R not increasing as band 2 thins: at s2=%.3f R=%v prev=%v", s, r, prev)
		}
		prev = r
	}
}

// SetState validates persisted values.
func TestSetState(t *testing.T) {
	tr, _ := NewTrimmer()
	for _, c := range [][2]float64{{0.1, 0.2}, {1, 1}, {0.05, 1}} {
		if !tr.SetState(c[0], c[1]) {
			t.Errorf("SetState(%v) rejected", c)
		}
	}
	for _, c := range [][2]float64{{0, 1}, {0.04, 1}, {1.1, 1}, {math.NaN(), 1}, {-1, 1}} {
		if tr.SetState(c[0], c[1]) {
			t.Errorf("SetState(%v) accepted", c)
		}
	}
}

// A zero (absent) deadline must never abort a normal run.
func TestNoDeadline(t *testing.T) {
	tr, _ := NewTrimmer()
	if r := tr.Trim(0.12, 0.8); !r.OK {
		t.Fatal(r.Message)
	}
	if r := tr.Chase(1.75); !r.OK {
		t.Fatal(r.Message)
	}
}

// An already-expired deadline must abort before committing.
func TestExpiredDeadline(t *testing.T) {
	tr, _ := NewTrimmer()
	if r := tr.Trim(0.12, 0.8); !r.OK {
		t.Fatal(r.Message)
	}
	s1, s2 := tr.Sigma()
	r := tr.Chase(1.75)
	_ = r
	tr2, _ := NewTrimmer()
	tr2.SetState(s1, s2)
	res := tr2.TrimDeadline(0.1, 0.7, time.Now().Add(-time.Hour))
	if res.OK || res.Code != "timeout" {
		t.Fatalf("expired trim returned ok=%v code=%q", res.OK, res.Code)
	}
	if a, b := tr2.Sigma(); a != s1 || b != s2 {
		t.Fatal("expired trim changed state")
	}
	res = tr2.ChaseDeadline(1.9, time.Now().Add(-time.Hour))
	if res.OK || res.Code != "timeout" {
		t.Fatalf("expired chase returned ok=%v code=%q", res.OK, res.Code)
	}
	if a, b := tr2.Sigma(); a != s1 || b != s2 {
		t.Fatal("expired chase changed state")
	}
}
