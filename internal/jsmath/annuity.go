// The following is adapted from fdlibm (http://www.netlib.org/fdlibm).
//
// Copyright (C) 1993 by Sun Microsystems, Inc. All rights reserved.
// Developed at SunSoft, a Sun Microsystems, Inc. business.
// Permission to use, copy, modify, and distribute this software is freely
// granted, provided that this notice is preserved.
//
// The original source has been modified by Google Inc.
// Copyright 2016 the V8 project authors. All rights reserved.
//
// Log1p and Expm1 follow the argument reduction, coefficients and binary64
// intermediate rounding used by Node 22. Small differences in these functions
// propagate through the remaining mortgage balance in every forecast row.
package jsmath

import "math"

const (
	ln2Hi = 6.93147180369123816490e-01
	ln2Lo = 1.90821492927058770002e-10
)

func Log1p(x float64) float64 {
	hx := int32(math.Float64bits(x) >> 32)
	ax := uint32(hx) & 0x7fffffff
	var f, c float64
	var hu uint32
	k := 1
	if hx < 0x3fda827a {
		if ax >= 0x3ff00000 {
			if x == -1 {
				return math.Inf(-1)
			}
			return math.NaN()
		}
		if ax < 0x3e200000 {
			if ax < 0x3c900000 {
				return x
			}
			return contract(-Mul(x, x), .5, x)
		}
		if hx > 0 || hx <= int32(-1076707644) {
			k = 0
			f = x
			hu = 1
		}
	}
	if hx >= 0x7ff00000 {
		return x + x
	}
	if k != 0 {
		u := x
		if hx < 0x43400000 {
			u = 1 + x
		}
		bits := math.Float64bits(u)
		hu = uint32(bits >> 32)
		k = int(hu>>20) - 1023
		if hx < 0x43400000 {
			if k > 0 {
				c = 1 - (u - x)
			} else {
				c = x - (u - 1)
			}
			c /= u
		}
		hu &= 0xfffff
		high := hu | 0x3ff00000
		if hu >= 0x6a09e {
			k++
			high = hu | 0x3fe00000
			hu = (0x100000 - hu) >> 2
		}
		f = math.Float64frombits(uint64(high)<<32|uint64(uint32(bits))) - 1
	}
	hfsq := Mul(.5*f, f)
	dk := float64(k)
	if hu == 0 {
		if f == 0 {
			if k == 0 {
				return 0
			}
			return contract(dk, ln2Hi, contract(dk, ln2Lo, c))
		}
		r := Mul(hfsq, contract(-.66666666666666666, f, 1))
		if k == 0 {
			return f - r
		}
		return contract(dk, ln2Hi, f-(r-contract(dk, ln2Lo, c)))
	}
	s := f / (2 + f)
	z := s * s
	poly := 1.479819860511658591e-01
	poly = contract(z, poly, 1.531383769920937332e-01)
	poly = contract(z, poly, 1.818357216161805012e-01)
	poly = contract(z, poly, 2.222219843214978396e-01)
	poly = contract(z, poly, 2.857142874366239149e-01)
	poly = contract(z, poly, 3.999999999940941908e-01)
	r := Mul(z, contract(z, poly, 6.666666666666735130e-01))
	if k == 0 {
		return f - contract(-s, hfsq+r, hfsq)
	}
	tail := contract(s, hfsq+r, contract(dk, ln2Lo, c))
	return contract(dk, ln2Hi, f-(hfsq-tail))
}

func Expm1(x float64) float64 {
	hx := uint32(math.Float64bits(x)>>32) & 0x7fffffff
	if hx >= 0x4043687a {
		if math.IsNaN(x) || math.IsInf(x, 1) {
			return x
		}
		if x > 7.09782712893383973096e+02 {
			return math.Inf(1)
		}
		if x < 0 {
			return -1
		}
	}
	var k int
	var c float64
	if hx > 0x3fd62e42 {
		var hi, lo float64
		if hx < 0x3ff0a2b2 {
			k = 1
			if x < 0 {
				k = -1
			}
			hi = contract(-float64(k), ln2Hi, x)
			lo = Mul(float64(k), ln2Lo)
		} else {
			k = int(contract(1.44269504088896338700e+00, x, math.Copysign(.5, x)))
			hi = contract(-float64(k), ln2Hi, x)
			lo = Mul(float64(k), ln2Lo)
		}
		x = hi - lo
		c = (hi - x) - lo
	} else if hx < 0x3c900000 {
		return x
	}
	hfx := .5 * x
	hxs := Mul(x, hfx)
	poly := -2.01099218183624371326e-07
	poly = contract(hxs, poly, 4.00821782732936239552e-06)
	poly = contract(hxs, poly, -7.93650757867487942473e-05)
	poly = contract(hxs, poly, 1.58730158725481460165e-03)
	poly = contract(hxs, poly, -3.33333333333331316428e-02)
	r := contract(hxs, poly, 1)
	t := contract(-r, hfx, 3)
	e := Mul(hxs, (r-t)/contract(-x, t, 6))
	if k == 0 {
		return x - contract(x, e, -hxs)
	}
	e = contract(x, e-c, -c)
	e -= hxs
	if k == -1 {
		return contract(.5, x-e, -.5)
	}
	if k == 1 {
		if x < -0.25 {
			return -2 * (e - (x + .5))
		}
		return contract(2, x-e, 1)
	}
	if k <= -2 || k > 56 {
		return math.Ldexp(1-(e-x), k) - 1
	}
	if k < 20 {
		return math.Ldexp((1-math.Ldexp(1, -k))-(e-x), k)
	}
	return math.Ldexp(1+(x-(e+math.Ldexp(1, -k))), k)
}
