package imgscale

import (
	"image"
	"image/color"
	"math"
)

// Resize scales img down to w×h by averaging the area each output pixel
// covers, in linear light with premultiplied alpha. Averaging gamma-encoded
// values darkens fine detail (a black-and-white checkerboard averages to a
// grey darker than it looks); averaging unpremultiplied colour bleeds the
// colour of transparent pixels into their neighbours' edges.
//
// Memory is one output row of accumulators and one source row, plus the
// output picture: the source is read row by row and never copied.
//
// It only scales down. A size at or above the source in either direction
// copies that direction one to one.
func Resize(img image.Image, w, h int) *image.RGBA {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	w = max(1, min(w, sw))
	h = max(1, min(h, sh))
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xs := spans(sw, w)
	ys := spans(sh, h)
	read := rowReader(img)

	src := make([]float32, sw*4) // one source row, linear premultiplied
	hrow := make([]float32, w*4) // that row scaled horizontally
	acc := make([]float32, w*4)  // the output row being built
	yi := 0                      // output row being built
	for sy := 0; sy < sh; sy++ {
		read(sy, src)
		for x, s := range xs {
			var r, g, bl, a float32
			for k, wt := range s.w {
				p := src[(s.start+k)*4:]
				r += p[0] * wt
				g += p[1] * wt
				bl += p[2] * wt
				a += p[3] * wt
			}
			o := hrow[x*4:]
			o[0], o[1], o[2], o[3] = r, g, bl, a
		}
		// This source row adds to every output row whose span covers it:
		// one or two, since the scale is at least one.
		for ; yi < h; yi++ {
			s := ys[yi]
			k := sy - s.start
			if k < 0 {
				break
			}
			if k < len(s.w) {
				wt := s.w[k]
				for i := range acc {
					acc[i] += hrow[i] * wt
				}
			}
			if sy < s.start+len(s.w)-1 {
				break // this output row takes more source rows
			}
			emit(dst, yi, acc)
			clear(acc)
		}
	}
	return dst
}

// span is the run of source pixels one output pixel averages, with weights
// summing to one.
type span struct {
	start int
	w     []float32
}

func spans(src, dst int) []span {
	out := make([]span, dst)
	scale := float64(src) / float64(dst)
	for i := range out {
		lo := float64(i) * scale
		hi := float64(i+1) * scale
		start := int(math.Floor(lo))
		end := min(int(math.Ceil(hi)), src)
		ws := make([]float32, end-start)
		for k := range ws {
			p0 := math.Max(lo, float64(start+k))
			p1 := math.Min(hi, float64(start+k+1))
			ws[k] = float32((p1 - p0) / scale)
		}
		out[i] = span{start, ws}
	}
	return out
}

// toLinear maps an 8-bit sRGB value to linear light; fromLinear maps back
// through a 4096-step table.
var toLinear, fromLinear = func() ([256]float32, [4097]uint8) {
	var tl [256]float32
	for i := range tl {
		c := float64(i) / 255
		if c <= 0.04045 {
			tl[i] = float32(c / 12.92)
		} else {
			tl[i] = float32(math.Pow((c+0.055)/1.055, 2.4))
		}
	}
	var fl [4097]uint8
	for i := range fl {
		l := float64(i) / 4096
		var c float64
		if l <= 0.0031308 {
			c = l * 12.92
		} else {
			c = 1.055*math.Pow(l, 1/2.4) - 0.055
		}
		fl[i] = uint8(math.Round(math.Max(0, math.Min(1, c)) * 255))
	}
	return tl, fl
}()

func enc(l float32) uint8 {
	i := int(l*4096 + 0.5)
	if i < 0 {
		i = 0
	} else if i > 4096 {
		i = 4096
	}
	return fromLinear[i]
}

// emit writes one accumulated row: unpremultiply, back to sRGB, then
// premultiply again in 8 bits as image.RGBA stores it.
func emit(dst *image.RGBA, y int, acc []float32) {
	row := dst.Pix[y*dst.Stride:]
	for x := 0; x < len(acc)/4; x++ {
		p := acc[x*4:]
		a := p[3]
		o := row[x*4:]
		switch {
		case a <= 0:
			o[0], o[1], o[2], o[3] = 0, 0, 0, 0
		case a >= 0.9995:
			o[0], o[1], o[2], o[3] = enc(p[0]), enc(p[1]), enc(p[2]), 255
		default:
			a8 := uint8(math.Round(float64(a) * 255))
			pm := func(v float32) uint8 {
				c := uint32(enc(v/a)) * uint32(a8)
				return uint8((c + 127) / 255)
			}
			o[0], o[1], o[2], o[3] = pm(p[0]), pm(p[1]), pm(p[2]), a8
		}
	}
}

// rowReader returns a function that fills dst with row y of img as linear,
// premultiplied RGBA floats. The common decoder outputs have direct paths;
// anything else goes through the color model.
func rowReader(img image.Image) func(y int, dst []float32) {
	b := img.Bounds()
	switch m := img.(type) {
	case *image.YCbCr:
		return func(y int, dst []float32) {
			for x := 0; x < b.Dx(); x++ {
				yi := m.YOffset(b.Min.X+x, b.Min.Y+y)
				ci := m.COffset(b.Min.X+x, b.Min.Y+y)
				r, g, bl := color.YCbCrToRGB(m.Y[yi], m.Cb[ci], m.Cr[ci])
				d := dst[x*4:]
				d[0], d[1], d[2], d[3] = toLinear[r], toLinear[g], toLinear[bl], 1
			}
		}
	case *image.Gray:
		return func(y int, dst []float32) {
			row := m.Pix[y*m.Stride:]
			for x := 0; x < b.Dx(); x++ {
				v := toLinear[row[x]]
				d := dst[x*4:]
				d[0], d[1], d[2], d[3] = v, v, v, 1
			}
		}
	case *image.NRGBA:
		return func(y int, dst []float32) {
			row := m.Pix[y*m.Stride:]
			for x := 0; x < b.Dx(); x++ {
				p := row[x*4:]
				a := float32(p[3]) / 255
				d := dst[x*4:]
				d[0], d[1], d[2], d[3] = toLinear[p[0]]*a, toLinear[p[1]]*a, toLinear[p[2]]*a, a
			}
		}
	case *image.RGBA:
		return func(y int, dst []float32) {
			row := m.Pix[y*m.Stride:]
			for x := 0; x < b.Dx(); x++ {
				p := row[x*4:]
				d := dst[x*4:]
				if p[3] == 255 {
					d[0], d[1], d[2], d[3] = toLinear[p[0]], toLinear[p[1]], toLinear[p[2]], 1
					continue
				}
				if p[3] == 0 {
					d[0], d[1], d[2], d[3] = 0, 0, 0, 0
					continue
				}
				a := float32(p[3]) / 255
				un := func(v uint8) float32 { return toLinear[min(255, (int(v)*255+int(p[3])/2)/int(p[3]))] * a }
				d[0], d[1], d[2], d[3] = un(p[0]), un(p[1]), un(p[2]), a
			}
		}
	}
	return func(y int, dst []float32) {
		for x := 0; x < b.Dx(); x++ {
			c := color.NRGBA64Model.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA64)
			a := float32(c.A) / 65535
			d := dst[x*4:]
			d[0] = lin16(c.R) * a
			d[1] = lin16(c.G) * a
			d[2] = lin16(c.B) * a
			d[3] = a
		}
	}
}

func lin16(v uint16) float32 {
	c := float64(v) / 65535
	if c <= 0.04045 {
		return float32(c / 12.92)
	}
	return float32(math.Pow((c+0.055)/1.055, 2.4))
}

func toGray(img image.Image) *image.Gray {
	b := img.Bounds()
	g := image.NewGray(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			g.Set(x, y, img.At(x, y))
		}
	}
	return g
}
