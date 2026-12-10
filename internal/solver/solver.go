package solver

import (
	"errors"
	"math"
)

// Geometry fractions of the two bands.
const (
	band1X0, band1X1 = 0.25, 0.375
	band1Y1          = 0.75
	band2X0, band2X1 = 0.625, 0.75
	band2Y0          = 0.25
)

// Grid is a validated N x N cell-centred mesh.  N must be a multiple of 8 so
// every band edge is a cell boundary and each band is a union of whole cells.
type Grid struct {
	N    int
	h    float64
	mask []uint8 // 0 base, 1 band 1, 2 band 2
	sig  []float64

	// Face conductances and operator data, rebuilt for every (s1,s2).
	gx, gy []float64
	diag   []float64
	rhs    []float64

	// Electric operator in banded lower-triangular form, plus its LDL^T
	// factorisation.
	pab []float64

	// Temperature operator (constant coefficients), factorised once.
	tat []float64

	phi  []float64
	tsrc []float64
	tmp  []float64
	tmp2 []float64
}

// NewGrid builds one grid.  n must be a positive multiple of 8 (at most 512).
func NewGrid(n int) (*Grid, error) {
	if n < 8 || n%8 != 0 {
		return nil, errors.New("grid size must be a positive multiple of 8")
	}
	if n > 512 {
		return nil, errors.New("grid size too large")
	}
	g := &Grid{N: n, h: 1 / float64(n)}
	g.mask = make([]uint8, n*n)
	g.sig = make([]float64, n*n)
	edge := func(f float64) int { return int(math.Round(f * float64(n))) }
	b1x0, b1x1 := edge(band1X0), edge(band1X1)
	b1y1 := edge(band1Y1)
	b2x0, b2x1 := edge(band2X0), edge(band2X1)
	b2y0 := edge(band2Y0)
	for j := 0; j < n; j++ {
		for i := 0; i < n; i++ {
			id := j*n + i
			switch {
			case i >= b1x0 && i < b1x1 && j < b1y1:
				g.mask[id] = 1
			case i >= b2x0 && i < b2x1 && j >= b2y0:
				g.mask[id] = 2
			}
			g.sig[id] = 1
		}
	}
	nn := n * n
	g.gx = make([]float64, nn)
	g.gy = make([]float64, nn)
	g.diag = make([]float64, nn)
	g.rhs = make([]float64, nn)
	g.pab = make([]float64, nn*(n+1))
	g.phi = make([]float64, nn)
	g.tsrc = make([]float64, nn)
	g.tmp = make([]float64, nn)
	g.tmp2 = make([]float64, nn)

	// Temperature operator: (-lap + 4) scaled by h^2, Neumann on all sides.
	g.tat = make([]float64, nn*(n+1))
	h2 := g.h * g.h
	for id := 0; id < nn; id++ {
		i, j := id%n, id/n
		deg := 0.0
		if i > 0 {
			deg++
		}
		if i < n-1 {
			deg++
		}
		if j > 0 {
			deg++
		}
		if j < n-1 {
			deg++
		}
		row := id * (n + 1)
		g.tat[row] = 4*h2 + deg
		if i > 0 {
			g.tat[row+1] = -1
		}
		if j > 0 {
			g.tat[row+n] = -1
		}
	}
	if !bandFactor(g.tat, nn, n) {
		return nil, errors.New("temperature operator is not positive definite")
	}
	return g, nil
}

// harm returns the harmonic mean of two conductivities.
func harm(a, b float64) float64 { return 2 * a * b / (a + b) }

// update rebuilds the conductivity-dependent operator data for s1,s2.
func (g *Grid) update(s1, s2 float64) {
	n, N := g.N*g.N, g.N
	for id, m := range g.mask {
		switch m {
		case 1:
			g.sig[id] = s1
		case 2:
			g.sig[id] = s2
		default:
			g.sig[id] = 1
		}
	}
	for id := 0; id < n; id++ {
		i, j := id%N, id/N
		c := g.sig[id]
		var gx, gy float64
		if i < N-1 {
			gx = harm(c, g.sig[id+1])
		}
		if j < N-1 {
			gy = harm(c, g.sig[id+N])
		}
		g.gx[id], g.gy[id] = gx, gy
	}
	for id := 0; id < n; id++ {
		i, j := id%N, id/N
		c := g.sig[id]
		d := 0.0
		if i > 0 {
			d += g.gx[id-1]
		} else {
			d += 2 * c
		}
		if i < N-1 {
			d += g.gx[id]
		} else {
			d += 2 * c
		}
		if j > 0 {
			d += g.gy[id-N]
		}
		if j < N-1 {
			d += g.gy[id]
		}
		g.diag[id] = d
		if i == 0 {
			g.rhs[id] = 2 * c
		} else {
			g.rhs[id] = 0
		}
	}
}

// assemblePhiBand writes the lower band of the electric operator.
func (g *Grid) assemblePhiBand(ab []float64) {
	n, N, bw := g.N*g.N, g.N, g.N
	for i := range ab {
		ab[i] = 0
	}
	for id := 0; id < n; id++ {
		i, j := id%N, id/N
		row := id * (bw + 1)
		ab[row] = g.diag[id]
		if i > 0 {
			ab[row+1] = -g.gx[id-1]
		}
		if j > 0 {
			ab[row+N] = -g.gy[id-N]
		}
	}
}

// bandFactor computes an LDL^T factorisation of the SPD matrix stored as its
// lower band: ab[i*(bw+1)+k] = A(i, i-k).  The inner loop keeps four partial
// sums so the floating-point dependency chain does not dominate runtime.
func bandFactor(ab []float64, n, bw int) bool {
	stride := bw + 1
	for j := 0; j < n; j++ {
		base := j * stride
		d := ab[base]
		if !(d > 0) {
			return false
		}
		imax := j + bw
		if imax >= n {
			imax = n - 1
		}
		kminJ := j - bw
		if kminJ < 0 {
			kminJ = 0
		}
		for i := j + 1; i <= imax; i++ {
			ai := i * stride
			kmin := i - bw
			if kmin < 0 {
				kmin = 0
			}
			if kmin < kminJ {
				kmin = kminJ
			}
			s0, s1, s2, s3 := 0.0, 0.0, 0.0, 0.0
			k := kmin
			for ; k+3 < j; k += 4 {
				s0 += ab[ai+i-k] * ab[base+j-k] * ab[k*stride]
				s1 += ab[ai+i-k-1] * ab[base+j-k-1] * ab[(k+1)*stride]
				s2 += ab[ai+i-k-2] * ab[base+j-k-2] * ab[(k+2)*stride]
				s3 += ab[ai+i-k-3] * ab[base+j-k-3] * ab[(k+3)*stride]
			}
			for ; k < j; k++ {
				s0 += ab[ai+i-k] * ab[base+j-k] * ab[k*stride]
			}
			l := (ab[ai+i-j] - (s0 + s1 + s2 + s3)) / d
			ab[ai+i-j] = l
			// Eliminating column j updates the trailing diagonal block.
			ab[ai] -= l * l * d
		}
	}
	return true
}

// bandSolve solves L D L^T x = b in place.
func bandSolve(ab []float64, n, bw int, b []float64) {
	stride := bw + 1
	for i := 0; i < n; i++ {
		s := b[i]
		kmin := i - bw
		if kmin < 0 {
			kmin = 0
		}
		ai := i * stride
		for k := kmin; k < i; k++ {
			s -= ab[ai+i-k] * b[k]
		}
		b[i] = s
	}
	for i := 0; i < n; i++ {
		b[i] /= ab[i*stride]
	}
	for i := n - 1; i >= 0; i-- {
		s := b[i]
		imax := i + bw
		if imax >= n {
			imax = n - 1
		}
		for k := i + 1; k <= imax; k++ {
			s -= ab[k*stride+(k-i)] * b[k]
		}
		b[i] = s
	}
}

// Eval contains the diagnostics of one evaluation at one resolution.
type Eval struct {
	R, Peak, Sum4T, EnergyErr, CurrentErr float64
	PeakX, PeakY                          float64
	Phi, T                                []float64 // optional fields
}

// SolveR solves the electric problem and returns the sheet resistance (the
// left-contact voltage for unit through-current) plus the flux-balance error.
// The potential is left scaled to the unit-contact problem in g.phi.
func (g *Grid) SolveR(s1, s2 float64) (R, currentErr float64) {
	g.update(s1, s2)
	n, N := g.N*g.N, g.N
	g.assemblePhiBand(g.pab)
	if !bandFactor(g.pab, n, g.N) {
		return math.Inf(1), math.Inf(1)
	}
	phi := g.phi
	copy(phi, g.rhs)
	bandSolve(g.pab, n, g.N, phi)
	var I, Iout float64
	for j := 0; j < N; j++ {
		I += 2 * g.sig[j*N] * (1 - phi[j*N])
		Iout += 2 * g.sig[j*N+N-1] * phi[j*N+N-1]
	}
	if !(I > 0) || math.IsInf(I, 0) {
		return math.Inf(1), math.Inf(1)
	}
	return 1 / I, math.Abs(I - Iout)
}

// heatPeak solves the thermal problem for the current phi (already scaled so
// the left contact is at R) and returns the peak and the 4T integral.
func (g *Grid) heatPeak(R float64) (peak, sum4, peakX, peakY float64) {
	n, N := g.N*g.N, g.N
	phi := g.phi
	src := g.tsrc
	for id := 0; id < n; id++ {
		i, j := id%N, id/N
		c := g.sig[id]
		var en float64
		if i > 0 {
			d := phi[id] - phi[id-1]
			en += 0.5 * g.gx[id-1] * d * d
		} else {
			d := R - phi[id]
			en += 2 * c * d * d
		}
		if i < N-1 {
			d := phi[id] - phi[id+1]
			en += 0.5 * g.gx[id] * d * d
		} else {
			d := phi[id]
			en += 2 * c * d * d
		}
		if j > 0 {
			d := phi[id] - phi[id-N]
			en += 0.5 * g.gy[id-N] * d * d
		}
		if j < N-1 {
			d := phi[id] - phi[id+N]
			en += 0.5 * g.gy[id] * d * d
		}
		src[id] = en
	}
	t := g.tmp
	copy(t, src)
	bandSolve(g.tat, n, g.N, t)
	h := g.h
	h2 := h * h
	pi, pj := 0, 0
	for id := 0; id < n; id++ {
		v := t[id]
		if v > peak {
			peak = v
			pi, pj = id%N, id/N
		}
		sum4 += 4 * v * h2
	}
	return peak, sum4, (float64(pi) + 0.5) * h, (float64(pj) + 0.5) * h
}

// evalFromScratch runs both solves for band values s1,s2.  It exists so the
// root finder can obtain a full evaluation at the root without reusing the
// potential of an intermediate Newton step (the thermal source is assembled
// from a freshly solved, R-scaled potential).
func (g *Grid) evalFromScratch(s1, s2 float64) *Eval {
	return g.Eval(s1, s2, false)
}

// Eval evaluates the sheet for band values s1,s2.  When fields is true the
// phi and T arrays are attached (fresh allocations, safe to retain).
func (g *Grid) Eval(s1, s2 float64, fields bool) *Eval {
	R, cerr := g.SolveR(s1, s2)
	e := &Eval{R: R, CurrentErr: cerr}
	if math.IsInf(R, 0) {
		e.Peak, e.Sum4T, e.EnergyErr = math.Inf(1), math.Inf(1), math.Inf(1)
		return e
	}
	n := g.N * g.N
	for k := 0; k < n; k++ {
		g.phi[k] *= R
	}
	peak, sum4, px, py := g.heatPeak(R)
	e.Peak, e.Sum4T, e.EnergyErr = peak, sum4, math.Abs(sum4-R)
	e.PeakX, e.PeakY = px, py
	if fields {
		e.Phi = append([]float64(nil), g.phi...)
		e.T = append([]float64(nil), g.tmp...)
	}
	return e
}
