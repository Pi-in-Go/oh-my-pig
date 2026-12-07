package ansi

import (
	"math"
	"sync"
)

// Session accent color derivation ported verbatim from omp 19.4.7:
//   - packages/utils/src/color.ts (OKLab/OKLCH, computeMaxSaturation, oklchCusp, oklchToHex, relativeLuminance)
//   - packages/coding-agent/src/ui/theme/accent-hue.ts (majorThemeHues, isHueClear, accentAtHue)
//   - packages/coding-agent/src/ui/status/accent.ts (DARK_ARC, titleHash, clearHue, sessionAccentHex)

const (
	accentGrayChroma         = 0.03
	accentMinHueGap          = 10.0
	accentDarkMaxLightness   = 0.88
	accentDarkMinLightness   = 0.65
	accentMinChroma          = 0.05
	accentMaxChroma          = 0.21
	accentFallbackChromaFrac = 0.7
	accentGamutEpsilon       = 1e-4
)

// majorTitaniumAccentKeys mirrors MAJOR_COLORS in accent-hue.ts:9-27.
var majorTitaniumAccentKeys = []string{
	"accent",
	"border",
	"borderAccent",
	"borderMuted",
	"success",
	"error",
	"warning",
	"mdHeading",
	"mdLink",
	"mdCode",
	"mdCodeBlock",
	"mdQuoteBorder",
	"mdListBullet",
	"toolDiffAdded",
	"toolDiffRemoved",
	"customMessageLabel",
	"thinkingText",
}

type hueRange struct {
	from int
	to   int
}

var (
	darkArcOnce  sync.Once
	darkArcCache []hueRange

	titaniumHuesOnce  sync.Once
	titaniumHuesCache []float64

	sessionAccentMu    sync.Mutex
	sessionAccentCache = map[string]rgbTriplet{}
)

func linearizeChannel(ch uint8) float64 {
	c := float64(ch) / 255.0
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func delinearizeChannel(linear float64) float64 {
	var c float64
	if linear <= 0.0031308 {
		c = linear * 12.92
	} else {
		c = 1.055*math.Pow(linear, 1.0/2.4) - 0.055
	}
	return c * 255.0
}

func linearRgbToOklab(r, g, b float64) (L, a, bb float64) {
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	L = 0.2104542553*l + 0.793617785*m - 0.0040720468*s
	a = 1.9779984951*l - 2.428592205*m + 0.4505937099*s
	bb = 0.0259040371*l + 0.7827717662*m - 0.808675766*s
	return
}

func oklabToLinearRgb(L, a, b float64) (r, g, bb float64) {
	l_ := L + 0.3963377774*a + 0.2158037573*b
	m_ := L - 0.1055613458*a - 0.0638541728*b
	s_ := L - 0.0894841775*a - 1.291485548*b
	l := l_ * l_ * l_
	m := m_ * m_ * m_
	s := s_ * s_ * s_
	r = 4.0767416621*l - 3.3077115913*m + 0.2309699292*s
	g = -1.2684380046*l + 2.6097574011*m - 0.3413193965*s
	bb = -0.0041960863*l - 0.7034186147*m + 1.707614701*s
	return
}

func rgbToOklch(c rgbTriplet) (l, ch, h float64) {
	L, a, b := linearRgbToOklab(linearizeChannel(c.r), linearizeChannel(c.g), linearizeChannel(c.b))
	ch = math.Hypot(a, b)
	h = math.Atan2(b, a) * 180.0 / math.Pi
	if h < 0 {
		h += 360.0
	}
	return L, ch, h
}

func computeMaxSaturation(a, b float64) float64 {
	var k0, k1, k2, k3, k4, wl, wm, ws float64
	if -1.88170328*a-0.80936493*b > 1 {
		k0, k1, k2, k3, k4 = 1.19086277, 1.76576728, 0.59662641, 0.75515197, 0.56771245
		wl, wm, ws = 4.0767416621, -3.3077115913, 0.2309699292
	} else if 1.81444104*a-1.19445276*b > 1 {
		k0, k1, k2, k3, k4 = 0.73956515, -0.45954404, 0.08285427, 0.1254107, 0.14503204
		wl, wm, ws = -1.2684380046, 2.6097574011, -0.3413193965
	} else {
		k0, k1, k2, k3, k4 = 1.35733652, -0.00915799, -1.1513021, -0.50559606, 0.00692167
		wl, wm, ws = -0.0041960863, -0.7034186147, 1.707614701
	}
	S := k0 + k1*a + k2*b + k3*a*a + k4*a*b

	kl := 0.3963377774*a + 0.2158037573*b
	km := -0.1055613458*a - 0.0638541728*b
	ks := -0.0894841775*a - 1.291485548*b
	l_ := 1 + S*kl
	m_ := 1 + S*km
	s_ := 1 + S*ks
	f := wl*l_*l_*l_ + wm*m_*m_*m_ + ws*s_*s_*s_
	f1 := wl*3*kl*l_*l_ + wm*3*km*m_*m_ + ws*3*ks*s_*s_
	f2 := wl*6*kl*kl*l_ + wm*6*km*km*m_ + ws*6*ks*ks*s_
	return S - (f*f1)/(f1*f1-0.5*f*f2)
}

func oklchCusp(h float64) (l, c float64) {
	hRad := h * math.Pi / 180.0
	a := math.Cos(hRad)
	b := math.Sin(hRad)
	sCusp := computeMaxSaturation(a, b)
	r, g, bb := oklabToLinearRgb(1, sCusp*a, sCusp*b)
	maxC := math.Max(r, math.Max(g, bb))
	lCusp := math.Cbrt(1.0 / maxC)
	return lCusp, lCusp * sCusp
}

func hueDistance(a, b float64) float64 {
	d := math.Mod(math.Abs(a-b), 360.0)
	return math.Min(d, 360.0-d)
}

func inSrgbGamut(r, g, b float64) bool {
	return r >= -accentGamutEpsilon && r <= 1+accentGamutEpsilon &&
		g >= -accentGamutEpsilon && g <= 1+accentGamutEpsilon &&
		b >= -accentGamutEpsilon && b <= 1+accentGamutEpsilon
}

func oklchToRGB(l, c, h float64) rgbTriplet {
	l = math.Max(0, math.Min(1, l))
	hRad := h * math.Pi / 180.0
	cos := math.Cos(hRad)
	sin := math.Sin(hRad)
	r, g, b := oklabToLinearRgb(l, c*cos, c*sin)
	if !inSrgbGamut(r, g, b) {
		lo, hi := 0.0, c
		for range 20 {
			mid := (lo + hi) / 2.0
			mr, mg, mb := oklabToLinearRgb(l, mid*cos, mid*sin)
			if inSrgbGamut(mr, mg, mb) {
				lo = mid
			} else {
				hi = mid
			}
		}
		r, g, b = oklabToLinearRgb(l, lo*cos, lo*sin)
	}
	clampByte := func(v float64) uint8 {
		n := int(math.Round(math.Max(0, math.Min(255, delinearizeChannel(v)))))
		if n < 0 {
			return 0
		}
		if n > 255 {
			return 255
		}
		return uint8(n)
	}
	return rgbTriplet{r: clampByte(r), g: clampByte(g), b: clampByte(b)}
}

func darkArc() []hueRange {
	darkArcOnce.Do(func() {
		start := -1
		for hue := 0; hue <= 360; hue++ {
			usable := false
			if hue < 360 {
				l, _ := oklchCusp(float64(hue))
				usable = l <= accentDarkMaxLightness
			}
			if usable && start < 0 {
				start = hue
			} else if !usable && start >= 0 {
				darkArcCache = append(darkArcCache, hueRange{from: start, to: hue - 1})
				start = -1
			}
		}
	})
	return darkArcCache
}

func arcSize(arc []hueRange) int {
	size := 0
	for _, r := range arc {
		size += r.to - r.from + 1
	}
	return size
}

func arcHue(arc []hueRange, position int) int {
	rest := position
	for _, r := range arc {
		if rest <= r.to-r.from {
			return r.from + rest
		}
		rest -= r.to - r.from + 1
	}
	if len(arc) == 0 {
		return 0
	}
	return arc[len(arc)-1].to
}

// titleHash mirrors titleHash in packages/coding-agent/src/ui/status/accent.ts:50-54
// using UTF-16 code units (matching JS String.prototype.charCodeAt).
func titleHash(title string) uint32 {
	var hash uint32 = 5381
	for _, r := range title {
		if r <= 0xFFFF {
			hash = ((hash << 5) + hash) ^ uint32(r)
		} else {
			// Surrogate pair (same two charCodeAt values JS sees for astral runes like emoji).
			v := uint32(r - 0x10000)
			hi := 0xD800 + (v >> 10)
			lo := 0xDC00 + (v & 0x3FF)
			hash = ((hash << 5) + hash) ^ hi
			hash = ((hash << 5) + hash) ^ lo
		}
	}
	return hash
}

func majorTitaniumHues() []float64 {
	titaniumHuesOnce.Do(func() {
		for _, key := range majorTitaniumAccentKeys {
			rgb, ok := titaniumFgColors[key]
			if !ok {
				continue
			}
			_, c, h := rgbToOklch(rgb)
			if !math.IsNaN(h) && !math.IsInf(h, 0) && c >= accentGrayChroma {
				titaniumHuesCache = append(titaniumHuesCache, h)
			}
		}
	})
	return titaniumHuesCache
}

func isHueClear(hue float64, taken []float64) bool {
	for _, other := range taken {
		if hueDistance(hue, other) < accentMinHueGap {
			return false
		}
	}
	return true
}

func clearHue(arc []hueRange, position int, taken []float64) int {
	size := arcSize(arc)
	if size <= 0 {
		return 0
	}
	at := func(p int) int {
		if p < 0 {
			p = 0
		}
		if p >= size {
			p = size - 1
		}
		return arcHue(arc, p)
	}
	if isHueClear(float64(at(position)), taken) {
		return at(position)
	}
	for step := 1; step < size; step++ {
		if isHueClear(float64(at(position+step)), taken) {
			return at(position + step)
		}
		if isHueClear(float64(at(position-step)), taken) {
			return at(position - step)
		}
	}
	return at(position)
}

func accentAtHueDark(hue float64, baseAccent rgbTriplet) rgbTriplet {
	cuspL, cuspC := oklchCusp(hue)
	accL, accC, accH := rgbToOklch(baseAccent)
	lightness := cuspL
	fraction := accentFallbackChromaFrac
	if !math.IsNaN(accL) && !math.IsNaN(accH) && accC >= accentGrayChroma {
		ownL, ownC := oklchCusp(accH)
		if accL <= ownL {
			lightness = (accL / ownL) * cuspL
		} else {
			lightness = cuspL + ((accL-ownL)/(1.0-ownL))*(1.0-cuspL)
		}
		fraction = accC / ownC
	}
	c := math.Max(accentMinChroma, math.Min(accentMaxChroma, fraction*cuspC))
	l := math.Max(accentDarkMinLightness, math.Min(accentDarkMaxLightness, lightness))
	return oklchToRGB(l, c, hue)
}

// sessionAccentRGB computes omp 19.4.7's per-session accent RGB from title
// under the titanium dark theme. Returns (zero, false) when title is empty or
// titanium is not active.
func (p palette) sessionAccentRGB(title string) (rgbTriplet, bool) {
	if !p.titanium || title == "" {
		return rgbTriplet{}, false
	}
	sessionAccentMu.Lock()
	if cached, ok := sessionAccentCache[title]; ok {
		sessionAccentMu.Unlock()
		return cached, true
	}
	sessionAccentMu.Unlock()

	arc := darkArc()
	size := arcSize(arc)
	pos := int(titleHash(title) % uint32(size))
	hue := clearHue(arc, pos, majorTitaniumHues())
	base := titaniumFgColors["accent"]
	rgb := accentAtHueDark(float64(hue), base)

	sessionAccentMu.Lock()
	if len(sessionAccentCache) >= 256 {
		clear(sessionAccentCache)
	}
	sessionAccentCache[title] = rgb
	sessionAccentMu.Unlock()
	return rgb, true
}

// sessionAccentFg wraps text in the session accent foreground when title is
// non-empty and titanium is active, else falls back to p.fg(fallbackToken, text).
func (p palette) sessionAccentFg(title, fallbackToken, text string) string {
	if text == "" {
		return ""
	}
	if rgb, ok := p.sessionAccentRGB(title); ok {
		return rgbFgAnsi(rgb, p.mode) + text + "\x1b[39m"
	}
	return p.fg(fallbackToken, text)
}
