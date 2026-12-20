package render

import (
	"hash/fnv"
	"math"

	"github.com/ab2525/kubetorio/bridge/internal/protocol"
)

// tintFor derives a stable, readable district tint from a namespace name.
// The hue comes from FNV-1a, while saturation and value stay fixed so every
// namespace has a similar visual weight. Colour therefore survives UID
// changes but not renames, which is the intended name-hash behaviour.
func tintFor(name string) protocol.Tint {
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(name))
	hue := float64(hash.Sum32() % 360)
	r, g, b := hsvToRGB(hue, 0.55, 0.90)
	return protocol.Tint{
		R: round3(r),
		G: round3(g),
		B: round3(b),
		A: 1,
	}
}

func hsvToRGB(hue, saturation, value float64) (float64, float64, float64) {
	chroma := value * saturation
	sector := hue / 60
	x := chroma * (1 - math.Abs(math.Mod(sector, 2)-1))
	m := value - chroma

	var r, g, b float64
	switch {
	case sector < 1:
		r, g, b = chroma, x, 0
	case sector < 2:
		r, g, b = x, chroma, 0
	case sector < 3:
		r, g, b = 0, chroma, x
	case sector < 4:
		r, g, b = 0, x, chroma
	case sector < 5:
		r, g, b = x, 0, chroma
	default:
		r, g, b = chroma, 0, x
	}
	return r + m, g + m, b + m
}

func round3(value float64) float64 {
	return math.Round(value*1000) / 1000
}
