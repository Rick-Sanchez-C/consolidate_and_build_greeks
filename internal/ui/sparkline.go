package ui

var sparkChars = []rune("▁▂▃▄▅▆▇█")

// Sparkline renders the last `width` values scaled to ▁..█.
// A flat or single-valued series renders as ▁.
func Sparkline(values []float64, width int) string {
	if len(values) == 0 || width < 1 {
		return ""
	}
	if len(values) > width {
		values = values[len(values)-width:]
	}
	lo, hi := values[0], values[0]
	for _, v := range values {
		if v < lo {
			lo = v
		}
		if v > hi {
			hi = v
		}
	}
	out := make([]rune, len(values))
	for i, v := range values {
		idx := 0
		if hi > lo {
			idx = int((v - lo) / (hi - lo) * float64(len(sparkChars)-1))
		}
		out[i] = sparkChars[idx]
	}
	return string(out)
}
