package engine

import "planfi/internal/jsmath"

func jsPow(x, y float64) float64    { return jsmath.Pow(x, y) }
func multiply(x, y float64) float64 { return jsmath.Mul(x, y) }
