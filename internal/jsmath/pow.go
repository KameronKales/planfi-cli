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
// Port of the fdlibm exponentiation path used by V8. Financial comparisons
// can magnify a one-ulp difference when subtracting 1 from a monthly factor.
package jsmath

import (
	"math"
	"runtime"
)

func highPart(x float64) float64 {
	return math.Float64frombits(math.Float64bits(x) & 0xffffffff00000000)
}

// Mul rounds the product before a following addition, as ECMAScript does.
func Mul(x, y float64) float64 { return float64(x * y) }

// V8's C++ fdlibm implementation contracts these polynomial steps on
// ARM64. Node's baseline x86-64 binaries use separate multiply and add.
func contract(x, y, addend float64) float64 {
	if runtime.GOARCH == "arm64" {
		return math.FMA(x, y, addend)
	}
	return Mul(x, y) + addend
}

func Pow(x, y float64) float64 {
	if x <= 0 || math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.Abs(y) > 1<<31 || x < 0x1p-1022 {
		return math.Pow(x, y)
	}
	switch y {
	case 0:
		return 1
	case 1:
		return x
	case -1:
		return 1 / x
	case 2:
		return x * x
	case .5:
		return math.Sqrt(x)
	}
	if x == 1 {
		return 1
	}
	const (
		l1   = 5.99999999999994648725e-01
		l2   = 4.28571428578550184252e-01
		l3   = 3.33333329818377432918e-01
		l4   = 2.72728123808534006489e-01
		l5   = 2.30660745775561754067e-01
		l6   = 2.06975017800338417784e-01
		cp   = 9.61796693925975554329e-01
		cpH  = 9.61796700954437255859e-01
		cpL  = -7.02846165095275826516e-09
		lg2  = 6.93147180559945286227e-01
		lg2H = 6.93147182464599609375e-01
		lg2L = -1.90465429995776804525e-09
	)
	word := uint32(math.Float64bits(x) >> 32)
	n := int(word>>20) - 1023
	fraction := word & 0xfffff
	word = fraction | 0x3ff00000
	base, dHi, dLo := 1.0, 0.0, 0.0
	interval := uint32(0)
	if fraction > 0x3988e {
		if fraction < 0xbb67a {
			base = 1.5
			interval = 1
			dHi = 5.84962487220764160156e-01
			dLo = 1.35003920212974897128e-08
		} else {
			n++
			word -= 0x100000
		}
	}
	ax := math.Float64frombits(uint64(word)<<32 | math.Float64bits(x)&0xffffffff)
	u := ax - base
	v := 1 / (ax + base)
	ss := u * v
	sh := highPart(ss)
	th := math.Float64frombits(uint64((word>>1|0x20000000)+0x80000+(interval<<18)) << 32)
	tl := ax - (th - base)
	sl := v * contract(-sh, tl, contract(-sh, th, u))
	s2 := ss * ss
	r := Mul(s2, s2) * contract(s2, contract(s2, contract(s2, contract(s2, contract(s2, l6, l5), l4), l3), l2), l1)
	r = contract(sl, sh+ss, r)
	s2 = sh * sh
	th = highPart(3 + s2 + r)
	tl = r - ((th - 3) - s2)
	u = sh * th
	v = contract(sl, th, Mul(tl, ss))
	ph := highPart(u + v)
	pl := v - (ph - u)
	zh := cpH * ph
	zl := contract(cpL, ph, Mul(pl, cp)) + dLo
	t := float64(n)
	t1 := highPart(((zh + zl) + dHi) + t)
	t2 := zl - (((t1 - t) - dHi) - zh)
	y1 := highPart(y)
	pl = contract(y-y1, t1, Mul(y, t2))
	ph = y1 * t1
	z := pl + ph
	if z >= 1024 || z <= -1075 {
		return math.Pow(x, y)
	}
	n = 0
	if math.Abs(z) > .5 {
		n = int(math.Round(z))
		ph -= float64(n)
	}
	t = highPart(pl + ph)
	u = t * lg2H
	v = contract(pl-(t-ph), lg2, Mul(t, lg2L))
	z = u + v
	w := v - (z - u)
	t = z * z
	const (
		p1 = 1.66666666666666019037e-01
		p2 = -2.77777777770155933842e-03
		p3 = 6.61375632143793436117e-05
		p4 = -1.65339022054652515390e-06
		p5 = 4.13813679705723846039e-08
	)
	t1 = contract(-t, contract(t, contract(t, contract(t, contract(t, p5, p4), p3), p2), p1), z)
	r = Mul(z, t1) / ((t1 - 2) - contract(z, w, w))
	return math.Ldexp(1-(r-z), n)
}
