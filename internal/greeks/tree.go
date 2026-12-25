// Package greeks prices options with a Cox-Ross-Rubinstein binomial tree and
// solves implied volatility with Brent's method, which is the vendor's
// documented method (https://massive.com/blog/greeks-and-implied-volatility).
// The free parameters the vendor does not publish were recovered from its
// output and are fixed in this package: American exercise, 100 steps, time in
// calendar days over 365, and the unadjusted close as spot.
//
// No closed-form model appears here, by design. Every price comes from the
// tree.
package greeks

import "math"

// Steps is the tree depth recovered from the vendor's output. Other depths
// reproduce its values materially worse.
const Steps = 100

type Style uint8

const (
	American Style = iota
	European
)

type Input struct {
	S, K, T, R, Q, Sigma float64
	Call                 bool
	Style                Style
}

// Price returns the option value at the root of the tree.
func Price(in Input, steps int) float64 {
	p, _, _, _ := tree(in, steps, false)
	return p
}

// Tree returns the root value plus delta and gamma from the nodes of the
// first two steps and theta per calendar day. steps must be at least 3: the
// gamma and theta extraction reads the step-2 node values, one step deeper
// than Price's minimum of 2, so a tree that shallow cannot supply them.
func Tree(in Input, steps int) (price, delta, gamma, thetaPerDay float64) {
	if steps < 3 {
		return math.NaN(), math.NaN(), math.NaN(), math.NaN()
	}
	return tree(in, steps, true)
}

// nodeSpot is the price at the node reached by j up-moves in i steps.
func nodeSpot(in Input, steps, j, i int) float64 {
	u := math.Exp(in.Sigma * math.Sqrt(in.T/float64(steps)))
	return in.S * math.Pow(u, float64(2*j-i))
}

func tree(in Input, steps int, withGreeks bool) (price, delta, gamma, thetaPerDay float64) {
	if steps < 2 || in.T <= 0 || in.Sigma <= 0 || in.S <= 0 {
		return math.NaN(), math.NaN(), math.NaN(), math.NaN()
	}
	n := steps
	dt := in.T / float64(n)
	u := math.Exp(in.Sigma * math.Sqrt(dt))
	d := 1 / u
	disc := math.Exp(-in.R * dt)
	p := (math.Exp((in.R-in.Q)*dt) - d) / (u - d)
	if p < 0 {
		p = 0
	} else if p > 1 {
		p = 1
	}
	sgn := 1.0
	if !in.Call {
		sgn = -1
	}
	// A node at step i with j up-moves sits at S*u^(2j-i).
	spot := func(j, i int) float64 { return nodeSpot(in, n, j, i) }
	v := make([]float64, n+1)
	for j := 0; j <= n; j++ {
		v[j] = math.Max(sgn*(spot(j, n)-in.K), 0)
	}
	var v1, s1 [2]float64
	var v2, s2 [3]float64
	for i := n - 1; i >= 0; i-- {
		for j := 0; j <= i; j++ {
			v[j] = disc * (p*v[j+1] + (1-p)*v[j])
			if in.Style == American {
				if ex := sgn * (spot(j, i) - in.K); ex > v[j] {
					v[j] = ex
				}
			}
		}
		if withGreeks && i == 2 {
			for j := 0; j < 3; j++ {
				v2[j], s2[j] = v[j], spot(j, 2)
			}
		}
		if withGreeks && i == 1 {
			for j := 0; j < 2; j++ {
				v1[j], s1[j] = v[j], spot(j, 1)
			}
		}
	}
	price = v[0]
	if !withGreeks {
		return price, 0, 0, 0
	}
	delta = (v1[1] - v1[0]) / (s1[1] - s1[0])
	up := (v2[2] - v2[1]) / (s2[2] - s2[1])
	down := (v2[1] - v2[0]) / (s2[1] - s2[0])
	gamma = (up - down) / (0.5 * (s2[2] - s2[0]))
	thetaPerDay = (v2[1] - price) / (2 * dt) / 365
	return price, delta, gamma, thetaPerDay
}
