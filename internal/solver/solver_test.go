package solver

import (
	"testing"
	"time"
)

// Uniform sheet: R = 1 exactly and all of the dissipation leaves through the
// contacts, so the 4T integral equals R.
func TestUniformSheet(t *testing.T) {
	for _, N := range []int{32, 64} {
		g, err := NewGrid(N)
		if err != nil {
			t.Fatal(err)
		}
		e := g.Eval(1, 1, false)
		if d := e.R - 1; d > 1e-9 || d < -1e-9 {
			t.Fatalf("N=%d uniform R = %v, want 1", N, e.R)
		}
		if e.EnergyErr > 1e-9 {
			t.Fatalf("N=%d energy err %v", N, e.EnergyErr)
		}
		if e.CurrentErr > 1e-9 {
			t.Fatalf("N=%d current err %v", N, e.CurrentErr)
		}
	}
}

// Band solver agrees with a dense direct solve of the same operator.
func TestBandMatchesDense(t *testing.T) {
	g, _ := NewGrid(8)
	g.update(0.12, 0.8)
	n, N := g.N*g.N, g.N
	a := make([][]float64, n)
	for i := range a {
		a[i] = make([]float64, n)
	}
	for id := 0; id < n; id++ {
		i, j := id%N, id/N
		a[id][id] = g.diag[id]
		if i > 0 {
			a[id][id-1] = -g.gx[id-1]
			a[id-1][id] = -g.gx[id-1]
		}
		if j > 0 {
			a[id][id-N] = -g.gy[id-N]
			a[id-N][id] = -g.gy[id-N]
		}
	}
	xd := denseSolve(a, g.rhs)
	g.assemblePhiBand(g.pab)
	if !bandFactor(g.pab, n, g.N) {
		t.Fatal("factorisation failed")
	}
	xb := append([]float64(nil), g.rhs...)
	bandSolve(g.pab, n, g.N, xb)
	for i := range xb {
		if d := xb[i] - xd[i]; d > 1e-10 || d < -1e-10 {
			t.Fatalf("band solve component %d off by %g", i, d)
		}
	}
}

func denseSolve(a [][]float64, b []float64) []float64 {
	n := len(b)
	m := make([][]float64, n)
	for i := range m {
		m[i] = make([]float64, n+1)
		copy(m[i], a[i])
		m[i][n] = b[i]
	}
	for c := 0; c < n; c++ {
		p := c
		for r := c + 1; r < n; r++ {
			if abs(m[r][c]) > abs(m[p][c]) {
				p = r
			}
		}
		m[c], m[p] = m[p], m[c]
		for r := c + 1; r < n; r++ {
			f := m[r][c] / m[c][c]
			for k := c; k <= n; k++ {
				m[r][k] -= f * m[c][k]
			}
		}
	}
	x := make([]float64, n)
	for i := n - 1; i >= 0; i-- {
		s := m[i][n]
		for k := i + 1; k < n; k++ {
			s -= m[i][k] * x[k]
		}
		x[i] = s / m[i][i]
	}
	return x
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// The acceptance scenario from the specification, end to end.
func TestSpecScenario(t *testing.T) {
	tr, err := NewTrimmer()
	if err != nil {
		t.Fatal(err)
	}

	// Fresh sheet, try (0.06, 1): fine peak 0.592 > 0.5, so it must be refused.
	r := tr.Trim(0.06, 1.0)
	t.Logf("trim(0.06,1)   -> %-8s fine R=%.4f peak=%.4f", r.Code, r.Fine.R, r.Fine.Peak)
	if r.OK || r.Code != "overtemp" {
		t.Fatalf("trim(0.06,1) should be refused as overtemp, got %q", r.Code)
	}
	assertNear(t, "R(0.06,1) fine", r.Fine.R, 1.727, 3e-3)
	assertNear(t, "peak(0.06,1) fine", r.Fine.Peak, 0.592, 3e-3)
	if s1, s2 := tr.Sigma(); s1 != 1 || s2 != 1 {
		t.Fatalf("refused trim changed state: (%v,%v)", s1, s2)
	}

	// Trim (0.12, 0.8) is accepted.
	r = tr.Trim(0.12, 0.8)
	t.Logf("trim(0.12,0.8) -> %-8s fine R=%.4f peak=%.4f", r.Code, r.Fine.R, r.Fine.Peak)
	if !r.OK {
		t.Fatalf("trim(0.12,0.8) should be accepted: %s", r.Message)
	}
	assertNear(t, "R(0.12,0.8) fine", r.Fine.R, 1.488, 3e-3)
	assertNear(t, "peak(0.12,0.8) fine", r.Fine.Peak, 0.455, 3e-3)

	// Chase to R = 1.75: band 1 stays at its present value, band 2 thins.
	r = tr.Chase(1.75)
	t.Logf("chase(1.75)    -> %-8s s=(%.4f,%.4f) fine R=%.4f peak=%.4f",
		r.Code, r.Fine.Sigma1, r.Fine.Sigma2, r.Fine.R, r.Fine.Peak)
	if !r.OK {
		t.Fatalf("chase(1.75) should be accepted: %s", r.Message)
	}
	assertNear(t, "chase 1.75 sigma1", r.Fine.Sigma1, 0.12, 1e-6)
	assertNear(t, "chase 1.75 sigma2", r.Fine.Sigma2, 0.238, 3e-3)
	assertNear(t, "chase 1.75 R", r.Fine.R, 1.75, 1e-6)
	assertNear(t, "chase 1.75 peak", r.Fine.Peak, 0.488, 3e-3)
	if r.Fine.Peak > PeakMax {
		t.Fatalf("committed a peak above 0.5")
	}

	// Chase to R = 2: the best solution is over temperature, so it is refused.
	r = tr.Chase(2.0)
	t.Logf("chase(2.0)     -> %-8s best peak=%.4f R=%.4f", r.Code, r.Fine.Peak, r.Fine.R)
	if r.OK || r.Code != "overtemp" {
		t.Fatalf("chase(2.0) should be refused as overtemp, got %q", r.Code)
	}
	assertNear(t, "chase 2.0 best peak", r.Fine.Peak, 0.532, 3e-3)
	if s1, s2 := tr.Sigma(); !(abs(s1-0.12) < 1e-9 && abs(s2-0.238) < 3e-3) {
		t.Fatalf("refused chase changed state: (%v,%v)", s1, s2)
	}
}

// Refusals must leave the committed state byte-for-byte untouched.
func TestRejectionsPreserveState(t *testing.T) {
	tr, _ := NewTrimmer()
	if r := tr.Trim(0.12, 0.8); !r.OK {
		t.Fatal(r.Message)
	}
	base1, base2 := tr.Sigma()

	cases := []struct {
		name string
		run  func() Result
		code string
	}{
		{"below floor", func() Result { return tr.Trim(0.04, 0.8) }, "bounds"},
		{"raise band 1", func() Result { return tr.Trim(0.9, 0.8) }, "bounds"},
		{"raise band 2", func() Result { return tr.Trim(0.12, 0.9) }, "bounds"},
		{"chase backwards", func() Result { return tr.Chase(1.4) }, "bounds"},
		{"chase unreachable", func() Result { return tr.Chase(9) }, "bounds"},
		{"chase overtemp", func() Result { return tr.Chase(2.0) }, "overtemp"},
	}
	for _, c := range cases {
		r := c.run()
		if r.OK || r.Code != c.code {
			t.Errorf("%s: got ok=%v code=%q, want code %q", c.name, r.OK, r.Code, c.code)
		}
		if s1, s2 := tr.Sigma(); s1 != base1 || s2 != base2 {
			t.Fatalf("%s changed the state to (%v,%v)", c.name, s1, s2)
		}
	}

	// Reset returns both bands to 1.
	if r := tr.Reset(); !r.OK {
		t.Fatal(r.Message)
	}
	if s1, s2 := tr.Sigma(); s1 != 1 || s2 != 1 {
		t.Fatalf("reset left (%v,%v)", s1, s2)
	}
}

// Both grids must satisfy the physics checks the console relies on.
func TestPhysicsChecks(t *testing.T) {
	for _, N := range []int{32, 64} {
		g, _ := NewGrid(N)
		for _, s := range [][2]float64{{0.05, 0.05}, {0.12, 0.8}, {0.06, 1}, {1, 1}} {
			e := g.Eval(s[0], s[1], false)
			if e.CurrentErr > 1e-8 {
				t.Errorf("N=%d sigma=%v: current mismatch %g > 1e-8", N, s, e.CurrentErr)
			}
			if e.EnergyErr > 1e-7 {
				t.Errorf("N=%d sigma=%v: |4T-R| = %g > 1e-7", N, s, e.EnergyErr)
			}
			if !(e.Peak > 0) {
				t.Errorf("N=%d sigma=%v: non-positive peak %g", N, s, e.Peak)
			}
		}
	}
}

// Chase results must have fine-grid R equal to the target and must be the
// lowest-peak admissible choice we can find by brute force on the level set.
// Starting from the untrimmed sheet keeps the admissible box large, so the
// comparison is a real search over two dimensions.
func TestChaseMinimisesPeak(t *testing.T) {
	tr, _ := NewTrimmer()
	const target = 1.75
	r := tr.Chase(target)
	if !r.OK {
		t.Fatal(r.Message)
	}
	best, bestS1, bestS2 := 1e9, 0.0, 0.0
	for k := 0; k <= 60; k++ {
		s1 := SigMin + (1-SigMin)*float64(k)/60
		s2, e, ok := tr.solveS2(tr.g64, s1, target, 0, 0, time.Time{})
		if !ok {
			continue
		}
		if e.Peak < best {
			best, bestS1, bestS2 = e.Peak, s1, s2
		}
	}
	t.Logf("chase peak=%.6f at (%.5f,%.5f); brute force peak=%.6f at (%.5f,%.5f)",
		r.Fine.Peak, r.Fine.Sigma1, r.Fine.Sigma2, best, bestS1, bestS2)
	if best >= 1e9 {
		t.Fatal("brute force found no feasible point")
	}
	if r.Fine.Peak > best+2e-3 {
		t.Fatalf("chase peak %.6f worse than brute-force %.6f", r.Fine.Peak, best)
	}
	if d := r.Fine.R - target; d > 1e-6 || d < -1e-6 {
		t.Fatalf("chase R %.9f not the target", r.Fine.R)
	}
}

// When the level set meets the admissible box in a single point, the chase
// must return exactly that point.
func TestChaseOnBoxCorner(t *testing.T) {
	tr, _ := NewTrimmer()
	if r := tr.Trim(0.12, 0.8); !r.OK {
		t.Fatal(r.Message)
	}
	r := tr.Chase(1.75)
	if !r.OK {
		t.Fatal(r.Message)
	}
	// r(sigma1, 0.238) > 1.75 for sigma1 < 0.12 and r(0.12, s2) < 1.75 for
	// s2 > 0.238, so the only admissible solution keeps band 1 at 0.12 and
	// puts band 2 on the level set.
	assertNear(t, "corner sigma1", r.Fine.Sigma1, 0.12, 1e-9)
	assertNear(t, "corner sigma2", r.Fine.Sigma2, 0.2378, 3e-3)
}

func assertNear(t *testing.T, what string, got, want, tol float64) {
	t.Helper()
	if d := got - want; d > tol || d < -tol {
		t.Errorf("%s = %v, want %v ± %v", what, got, want, tol)
	}
}
