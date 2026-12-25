package greeks

import "math"

// brent finds a root of f in [a,b] by Brent's method, the algorithm the vendor
// documents: inverse quadratic interpolation with a bisection fallback. It
// returns false when the interval is not bracketed or the iteration limit is
// reached.
func brent(f func(float64) float64, a, b, xtol float64, maxIter int) (float64, bool) {
	fa, fb := f(a), f(b)
	if fa == 0 {
		return a, true
	}
	if fb == 0 {
		return b, true
	}
	if fa*fb > 0 {
		return 0, false
	}
	if math.Abs(fa) < math.Abs(fb) {
		a, b = b, a
		fa, fb = fb, fa
	}
	c, fc := a, fa
	var dPrev float64
	mflag := true
	for i := 0; i < maxIter; i++ {
		if fb == 0 {
			return b, true
		}
		if math.Abs(b-a) <= xtol {
			return b, true
		}
		var s float64
		if fa != fc && fb != fc {
			s = a*fb*fc/((fa-fb)*(fa-fc)) +
				b*fa*fc/((fb-fa)*(fb-fc)) +
				c*fa*fb/((fc-fa)*(fc-fb))
		} else {
			s = b - fb*(b-a)/(fb-fa)
		}
		lo, hi := (3*a+b)/4, b
		if lo > hi {
			lo, hi = hi, lo
		}
		bisect := s <= lo || s >= hi ||
			(mflag && math.Abs(s-b) >= math.Abs(b-c)/2) ||
			(!mflag && math.Abs(s-b) >= math.Abs(c-dPrev)/2) ||
			(mflag && math.Abs(b-c) <= xtol) ||
			(!mflag && math.Abs(c-dPrev) <= xtol)
		if bisect {
			s = (a + b) / 2
			mflag = true
		} else {
			mflag = false
		}
		fs := f(s)
		dPrev, c, fc = c, b, fb
		if fa*fs < 0 {
			b, fb = s, fs
		} else {
			a, fa = s, fs
		}
		if math.Abs(fa) < math.Abs(fb) {
			a, b = b, a
			fa, fb = fb, fa
		}
	}
	return b, false
}
