package documents

import (
	"image"
	"math"
	"runtime"
	"sync"
	"sync/atomic"

	"golang.org/x/image/draw"
)

const bandRows = 32

func catmullRom(canvas *image.RGBA, picture image.Image) {
	sw, sh := picture.Bounds().Dx(), picture.Bounds().Dy()
	dw, dh := canvas.Rect.Dx(), canvas.Rect.Dy()
	horizontal, vertical := newSpread(dw, sw), newSpread(dh, sh)
	bands := (dh + bandRows - 1) / bandRows
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), bands) {
		wg.Go(func() {
			var row, tmp []float64
			for band := int(next.Add(1) - 1); band < bands; band = int(next.Add(1) - 1) {
				y0, y1 := band*bandRows, min((band+1)*bandRows, dh)
				lo, hi := sh, 0
				for _, w := range vertical.windows[y0:y1] {
					for _, t := range vertical.taps[w.i:w.j] {
						lo, hi = min(lo, t.coord), max(hi, t.coord+1)
					}
				}
				row, tmp = sized(row, 4*sw), sized(tmp, 4*dw*(hi-lo))
				for sy := lo; sy < hi; sy++ {
					spreadRow(tmp[4*dw*(sy-lo):], row, horizontal, readRow(picture, sy, row))
				}
				for dy := y0; dy < y1; dy++ {
					w := vertical.windows[dy]
					d := canvas.Pix[canvas.PixOffset(canvas.Rect.Min.X, canvas.Rect.Min.Y+dy):]
					for dx := range dw {
						var pr, pg, pb, pa float64
						for _, t := range vertical.taps[w.i:w.j] {
							p := tmp[4*(dw*(t.coord-lo)+dx):]
							pr += p[0] * t.weight
							pg += p[1] * t.weight
							pb += p[2] * t.weight
							pa += p[3] * t.weight
						}
						if pr > pa {
							pr = pa
						}
						if pg > pa {
							pg = pa
						}
						if pb > pa {
							pb = pa
						}
						d[4*dx+0] = uint8(ftou(pr*w.invTotal) >> 8)
						d[4*dx+1] = uint8(ftou(pg*w.invTotal) >> 8)
						d[4*dx+2] = uint8(ftou(pb*w.invTotal) >> 8)
						d[4*dx+3] = uint8(ftou(pa*w.invTotal) >> 8)
					}
				}
			}
		})
	}
	wg.Wait()
}

type tap struct {
	coord  int
	weight float64
}

type tapWindow struct {
	i, j                   int
	invTotal, invTotalFFFF float64
}

type spread struct {
	windows []tapWindow
	taps    []tap
}

func newSpread(dw, sw int) spread {
	kernel := draw.CatmullRom
	scale := float64(sw) / float64(dw)
	halfWidth, argScale := kernel.Support, 1.0
	if scale > 1 {
		halfWidth *= scale
		argScale = 1 / scale
	}
	s := spread{windows: make([]tapWindow, dw)}
	for x := range s.windows {
		center := (float64(x)+0.5)*scale - 0.5
		i := max(0, int(math.Floor(center-halfWidth)))
		j := max(i, min(sw, int(math.Ceil(center+halfWidth))))
		total, first := 0.0, len(s.taps)
		for coord := i; coord < j; coord++ {
			t := math.Abs((center - float64(coord)) * argScale)
			if t >= kernel.Support {
				continue
			}
			weight := kernel.At(t)
			if weight == 0 {
				continue
			}
			total += weight
			s.taps = append(s.taps, tap{coord, weight})
		}
		total = 1 / total
		s.windows[x] = tapWindow{first, len(s.taps), total, total / 0xffff}
	}
	return s
}

func readRow(picture image.Image, y int, row []float64) bool {
	b := picture.Bounds()
	y += b.Min.Y
	switch p := picture.(type) {
	case *image.RGBA:
		pix := p.Pix[p.PixOffset(b.Min.X, y):]
		for i := range 4 * b.Dx() {
			row[i] = float64(uint32(pix[i]) * 0x101)
		}
		return false
	case *image.NRGBA:
		pix := p.Pix[p.PixOffset(b.Min.X, y):]
		for x := range b.Dx() {
			a := uint32(pix[4*x+3]) * 0x101
			row[4*x+0] = float64(uint32(pix[4*x+0]) * a / 0xff)
			row[4*x+1] = float64(uint32(pix[4*x+1]) * a / 0xff)
			row[4*x+2] = float64(uint32(pix[4*x+2]) * a / 0xff)
			row[4*x+3] = float64(a)
		}
		return false
	case *image.Gray:
		pix := p.Pix[p.PixOffset(b.Min.X, y):]
		for x := range b.Dx() {
			v := float64(uint32(pix[x]) * 0x101)
			row[4*x+0], row[4*x+1], row[4*x+2] = v, v, v
		}
		return true
	case *image.YCbCr:
		switch p.SubsampleRatio {
		case image.YCbCrSubsampleRatio444, image.YCbCrSubsampleRatio422, image.YCbCrSubsampleRatio420, image.YCbCrSubsampleRatio440:
			for x := range b.Dx() {
				yy := int(p.Y[p.YOffset(b.Min.X+x, y)]) * 0x10101
				c := p.COffset(b.Min.X+x, y)
				cb, cr := int(p.Cb[c])-128, int(p.Cr[c])-128
				row[4*x+0] = float64(clamp16((yy + 91881*cr) >> 8))
				row[4*x+1] = float64(clamp16((yy - 22554*cb - 46802*cr) >> 8))
				row[4*x+2] = float64(clamp16((yy + 116130*cb) >> 8))
			}
			return true
		}
	}
	for x := range b.Dx() {
		r, g, bl, a := picture.At(b.Min.X+x, y).RGBA()
		row[4*x+0], row[4*x+1], row[4*x+2], row[4*x+3] = float64(r), float64(g), float64(bl), float64(a)
	}
	return false
}

func spreadRow(out, row []float64, s spread, opaque bool) {
	for x, w := range s.windows {
		var pr, pg, pb, pa float64
		if opaque {
			for _, t := range s.taps[w.i:w.j] {
				p := row[4*t.coord:]
				pr += p[0] * t.weight
				pg += p[1] * t.weight
				pb += p[2] * t.weight
			}
			pa = 1
		} else {
			for _, t := range s.taps[w.i:w.j] {
				p := row[4*t.coord:]
				pr += p[0] * t.weight
				pg += p[1] * t.weight
				pb += p[2] * t.weight
				pa += p[3] * t.weight
			}
			pa *= w.invTotalFFFF
		}
		o := out[4*x:]
		o[0], o[1], o[2], o[3] = pr*w.invTotalFFFF, pg*w.invTotalFFFF, pb*w.invTotalFFFF, pa
	}
}

func ftou(f float64) uint16 {
	i := int32(0xffff*f + 0.5)
	if i > 0xffff {
		return 0xffff
	}
	if i > 0 {
		return uint16(i)
	}
	return 0
}

func clamp16(v int) int {
	return min(max(v, 0), 0xffff)
}

func sized(s []float64, n int) []float64 {
	if cap(s) < n {
		return make([]float64, n)
	}
	return s[:n]
}
