package solver

import (
	"math"
	"time"
)

// Chase search limits.
const (
	chaseCoarseSamples = 11 // coarse profile samples along the level set
	chaseFineTrials    = 2  // coarse candidates re-solved on the fine grid
	chaseGridGapWarn   = 1e-6
)

// Chase finds an admissible trim with fine-grid sheet resistance equal to
// target and the smallest fine-grid peak temperature; it commits it only when
// that peak is <= 0.5.
//
// Feasible band-1 conductivities form an interval: R is strictly decreasing in
// both band conductivities, so for each s1 the level set R = target picks a
// unique s2 (when it exists), and existence itself is monotone in s1.  The peak
// along the level set is unimodal on the coarse grid, so a golden-section
// search around the best coarse sample locates the minimum, which is then
// re-solved and verified on the fine grid.
func (t *Trimmer) Chase(target float64) Result {
	return t.ChaseDeadline(target, time.Time{})
}

// ChaseDeadline is Chase with a wall-clock deadline.  The search aborts with
// code "timeout" before committing when the budget runs out.
func (t *Trimmer) ChaseDeadline(target float64, deadline time.Time) Result {
	start := time.Now()
	if !finite(target) {
		return Result{Code: "bad_input", Message: "target R must be a finite number"}
	}
	R0, _ := t.g64.SolveR(t.s1, t.s2)
	Rmax, _ := t.g64.SolveR(SigMin, SigMin)
	res := Result{MaxR: Rmax}
	// Report the committed state on both grids in every outcome, including
	// early rejections, so the console can always show the existing sheet.
	res.Fine = sampleOf(t.s1, t.s2, t.g64.Eval(t.s1, t.s2, false))
	res.Coarse = sampleOf(t.s1, t.s2, t.g32.Eval(t.s1, t.s2, false))
	if target <= R0*(1+1e-10) {
		res.Code = "bounds"
		res.Message = "target R must exceed the present fine-grid R"
		res.Elapsed = time.Since(start).Seconds()
		return res
	}
	if target >= Rmax*(1-1e-10) {
		res.Code = "bounds"
		res.Message = "target R is above the maximum reachable resistance"
		res.Elapsed = time.Since(start).Seconds()
		return res
	}

	// Coarse profile of the minimum peak along the level set.  For each s1 the
	// required s2 is found on the coarse grid; the peak is unimodal.
	type cand struct{ s1, s2, peak float64 }
	cs := make([]cand, 0, chaseCoarseSamples+1)
	for k := 0; k <= chaseCoarseSamples; k++ {
		s1 := SigMin + (t.s1-SigMin)*float64(k)/chaseCoarseSamples
		if expired(deadline) {
			res.Code = "timeout"
			res.Message = "search exceeded the 2 s budget; state unchanged"
			res.Elapsed = time.Since(start).Seconds()
			return res
		}
		s2, e, ok := t.solveS2(t.g32, s1, target, 0, 0, deadline)
		if !ok {
			continue
		}
		cs = append(cs, cand{s1, s2, e.Peak})
	}
	if len(cs) == 0 {
		res.Code = "no_solution"
		res.Message = "no admissible band combination reaches the target"
		res.Elapsed = time.Since(start).Seconds()
		return res
	}
	best := 0
	for i := range cs {
		if cs[i].peak < cs[best].peak {
			best = i
		}
	}
	// Refine the coarse minimum with a golden-section search on s1.
	lo, hi := SigMin, t.s1
	if best > 0 {
		lo = cs[best-1].s1
	}
	if best < len(cs)-1 {
		hi = cs[best+1].s1
	}
	if ref, ok := t.goldenS1(lo, hi, target, deadline); ok && ref.peak < cs[best].peak {
		cs = append(cs, ref)
	}
	if expired(deadline) {
		res.Code = "timeout"
		res.Message = "search exceeded the 2 s budget; state unchanged"
		res.Elapsed = time.Since(start).Seconds()
		return res
	}

	// The fine grid disagrees with the coarse one about which s1 is optimal;
	// evaluate several coarse candidates on the fine grid and take the best.
	order := make([]int, len(cs))
	for i := range order {
		order[i] = i
	}
	for i := 0; i < len(order); i++ {
		m := i
		for j := i + 1; j < len(order); j++ {
			if cs[order[j]].peak < cs[order[m]].peak {
				m = j
			}
		}
		order[i], order[m] = order[m], order[i]
	}
	nTry := chaseFineTrials
	if len(order) < nTry {
		nTry = len(order)
	}
	var bestFine *Eval
	var bestS1, bestS2 float64
	tryFine := func(s1 float64) {
		seed, slope, okSeed := t.coarseSeed(s1, target, deadline)
		if !okSeed {
			return
		}
		s2, e, ok := t.solveS2(t.g64, s1, target, seed, slope, deadline)
		if !ok {
			return
		}
		if math.Abs(e.R-target) > chaseGridGapWarn*math.Max(1, target) {
			return
		}
		if bestFine == nil || e.Peak < bestFine.Peak {
			bestFine, bestS1, bestS2 = e, s1, s2
		}
	}
	for k := 0; k < nTry; k++ {
		tryFine(cs[order[k]].s1)
	}
	if bestFine != nil {
		// Grid-transfer bias: polish the winner on the fine grid itself with a
		// golden-section search in s1, seeded by the coarse optimum.
		lo, hi := SigMin, t.s1
		if len(order) > 1 {
			// bracket the coarse best with its coarse neighbours
			for _, c := range cs {
				if c.s1 < bestS1 && c.s1 > lo {
					lo = c.s1
				}
				if c.s1 > bestS1 && c.s1 < hi {
					hi = c.s1
				}
			}
		}
		if pol, ok := t.goldenFine(lo, hi, target, bestS1, deadline); ok && pol.peak < bestFine.Peak {
			tryFine(pol.s1)
		}
	}
	if bestFine == nil {
		res.Code = "no_solution"
		res.Message = "no admissible band combination reaches the target"
		res.Elapsed = time.Since(start).Seconds()
		return res
	}
	if expired(deadline) {
		res.Code = "timeout"
		res.Message = "search exceeded the 2 s budget; state unchanged"
		res.Elapsed = time.Since(start).Seconds()
		return res
	}
	// Re-solve the committed candidate on the coarse grid for the reference
	// columns, and refresh the fine fields so the reported R and peak come
	// from a single, current evaluation.
	ce := t.g32.Eval(bestS1, bestS2, false)
	if fe := t.g64.Eval(bestS1, bestS2, false); math.Abs(fe.R-target) <= chaseGridGapWarn*math.Max(1, target) {
		bestFine = fe
	}
	res.Coarse = sampleOf(bestS1, bestS2, ce)
	res.Fine = sampleOf(bestS1, bestS2, bestFine)
	if bestFine.Peak > PeakMax {
		res.Code = "overtemp"
		res.Message = "fine-grid peak temperature exceeds 0.5"
		res.Elapsed = time.Since(start).Seconds()
		return res
	}
	t.s1, t.s2 = bestS1, bestS2
	res.OK, res.Code, res.Message = true, "ok", "chase committed"
	res.Elapsed = time.Since(start).Seconds()
	return res
}

// coarseSeed finds, on the coarse grid, the band-2 root together with a local
// slope dR/ds2.  The pair is used to seed fine-grid root solves: the coarse
// root is within ~1e-3 of the fine one and the slope transfers, so the fine
// iteration converges in a couple of steps.
func (t *Trimmer) coarseSeed(s1, target float64, deadline time.Time) (root, slope float64, ok bool) {
	root, _, ok = t.solveS2(t.g32, s1, target, 0, 0, deadline)
	if !ok {
		return 0, 0, false
	}
	hi := t.s2
	if hi > 1 {
		hi = 1
	}
	h := 0.01 * math.Max(root, 0.02)
	lo := math.Max(SigMin, root-h)
	up := math.Min(hi, root+h)
	ra, _ := t.g32.SolveR(s1, lo)
	rb, _ := t.g32.SolveR(s1, up)
	if up > lo {
		slope = (rb - ra) / (up - lo)
	}
	return root, slope, true
}

// solveS2 finds the band-2 conductivity for which R(s1,s2) = target on grid g.
// R is strictly decreasing in s2, so the root is unique.
//
// Strategy: bracket [SigMin, s2max], then take a few steps of a safeguarded
// Newton iteration seeded with the coarse-grid root and coarse-grid slope.
// The coarse root lands within ~1e-3 of the fine one, and the slope carries
// over, so the fine grid needs only a handful of solves.  It falls back to
// Illinois regula falsi if the slope seed is unavailable.  The function
// reports false when the target is outside the reachable range for this s1.
//
// On success it also returns the full evaluation at the root; the potential
// from the final Newton step is reused for the thermal solve, so the caller
// does not pay for a second electric solve.
func (t *Trimmer) solveS2(g *Grid, s1, target, seed, slopeSeed float64, deadline time.Time) (float64, *Eval, bool) {
	s2max := t.s2
	if s2max > 1 {
		s2max = 1
	}
	hi := math.Max(s2max, SigMin)
	rLo, _ := g.SolveR(s1, SigMin)
	if rLo < target {
		return 0, nil, false // even the floor is too conductive
	}
	if hi == SigMin {
		if math.Abs(rLo-target) <= 1e-9*math.Max(1, target) {
			e := g.Eval(s1, SigMin, false)
			return SigMin, e, true
		}
		return 0, nil, false
	}
	rHi, _ := g.SolveR(s1, hi)
	if !(rHi <= target) {
		return 0, nil, false // present conductivity is already too resistive
	}
	a, b := SigMin, hi
	fa, fb := rLo-target, rHi-target
	side := 0
	var x float64
	// Coarse seed: when solving on the fine grid, reuse the coarse root and
	// slope handed in by the caller.  Falling back to the midpoint keeps the
	// iteration correct when no seed is available.
	var slope float64
	if seed > 0 {
		x = math.Min(hi, math.Max(SigMin, seed))
		slope = slopeSeed
	}
	if !(x > a && x < b) {
		x = 0.5 * (a + b)
	}
	for it := 0; it < 100; it++ {
		if expired(deadline) {
			return 0, nil, false
		}
		r, _ := g.SolveR(s1, x)
		f := r - target
		if math.Abs(f) <= 1e-12*math.Max(1, target) || b-a <= 4e-16 {
			return x, g.evalFromScratch(s1, x), true
		}
		if f > 0 {
			a, fa = x, f
			if side == +1 {
				fb *= 0.5
			}
			side = +1
		} else {
			b, fb = x, f
			if side == -1 {
				fa *= 0.5
			}
			side = -1
		}
		// Newton step from the coarse slope, bracketed; fall back to a
		// regula-falsi step when the slope is missing or points outwards.
		next := math.NaN()
		if slope < 0 {
			next = x - f/slope
		}
		if !(next > a && next < b) {
			next = (a*fb - b*fa) / (fb - fa)
			if !(next > a && next < b) {
				next = 0.5 * (a + b)
			}
		}
		x = next
	}
	return x, g.evalFromScratch(s1, x), true
}

// goldenFine refines the fine-grid peak along the level set over s1 in
// [lo,hi], seeded with the best known s1.
func (t *Trimmer) goldenFine(lo, hi, target, seed float64, deadline time.Time) (struct {
	s1, s2, peak float64
}, bool) {
	type out = struct{ s1, s2, peak float64 }
	peakAt := func(s1 float64) (out, bool) {
		if expired(deadline) {
			return out{}, false
		}
		cs, sl, ok := t.coarseSeed(s1, target, deadline)
		if !ok {
			return out{}, false
		}
		s2, e, ok := t.solveS2(t.g64, s1, target, cs, sl, deadline)
		if !ok {
			return out{}, false
		}
		return out{s1, s2, e.Peak}, true
	}
	if !(hi > lo) {
		return out{}, false
	}
	bestV, have := peakAt(seed)
	if !have {
		return out{}, false
	}
	const phi = 0.6180339887498949
	a, b := lo, hi
	c := b - phi*(b-a)
	d := a + phi*(b-a)
	fc, okc := peakAt(c)
	fd, okd := peakAt(d)
	if !okc || !okd {
		return bestV, have
	}
	for it := 0; it < 3 && b-a > 5e-3; it++ {
		if expired(deadline) {
			break
		}
		if fc.peak < fd.peak {
			b, d, fd = d, c, fc
			c = b - phi*(b-a)
			var ok bool
			fc, ok = peakAt(c)
			if !ok {
				break
			}
		} else {
			a, c, fc = c, d, fd
			d = a + phi*(b-a)
			var ok bool
			fd, ok = peakAt(d)
			if !ok {
				break
			}
		}
	}
	for _, v := range []out{fc, fd} {
		if v.peak < bestV.peak {
			bestV = v
		}
	}
	return bestV, true
}

// goldenS1 minimises the coarse-grid peak along the level set over s1 in
// [lo,hi], returning the best sample.
func (t *Trimmer) goldenS1(lo, hi, target float64, deadline time.Time) (struct{ s1, s2, peak float64 }, bool) {
	type out = struct{ s1, s2, peak float64 }
	peakAt := func(s1 float64) (out, bool) {
		s2, e, ok := t.solveS2(t.g32, s1, target, 0, 0, deadline)
		if !ok {
			return out{}, false
		}
		return out{s1, s2, e.Peak}, true
	}
	if !(hi > lo) {
		if v, ok := peakAt(lo); ok {
			return v, true
		}
		return out{}, false
	}
	const phi = 0.6180339887498949
	a, b := lo, hi
	c := b - phi*(b-a)
	d := a + phi*(b-a)
	fc, okc := peakAt(c)
	fd, okd := peakAt(d)
	if !okc || !okd {
		// Fall back to scanning; the feasible set is an interval, so this can
		// only happen at an endpoint.
		bestV, have := out{}, false
		for k := 0; k <= 8; k++ {
			s1 := lo + (hi-lo)*float64(k)/8
			if v, ok := peakAt(s1); ok && (!have || v.peak < bestV.peak) {
				bestV, have = v, true
			}
		}
		return bestV, have
	}
	for it := 0; it < 14 && b-a > 3e-3; it++ {
		if fc.peak < fd.peak {
			b, d, fd = d, c, fc
			c = b - phi*(b-a)
			var ok bool
			fc, ok = peakAt(c)
			if !ok {
				break
			}
		} else {
			a, c, fc = c, d, fd
			d = a + phi*(b-a)
			var ok bool
			fd, ok = peakAt(d)
			if !ok {
				break
			}
		}
	}
	bestV, have := out{}, false
	for _, s1 := range []float64{0.5 * (a + b), c, d} {
		if v, ok := peakAt(s1); ok && (!have || v.peak < bestV.peak) {
			bestV, have = v, true
		}
	}
	return bestV, have
}

// MaxR returns the largest reachable fine-grid resistance (both bands at the
// conductivity floor).
func (t *Trimmer) MaxR() float64 {
	t.gridMu.Lock()
	defer t.gridMu.Unlock()
	r, _ := t.g64.SolveR(SigMin, SigMin)
	return r
}
