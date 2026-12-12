package browser

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"slices"
)

const (
	regionCell = 16
	maxRegions = 12
)

type pixelDiff struct {
	Pixels  int
	Changed int
	Regions []image.Rectangle
	Image   *image.NRGBA
}

func decodeNRGBA(data []byte) (*image.NRGBA, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if n, ok := img.(*image.NRGBA); ok && n.Rect.Min == (image.Point{}) {
		return n, nil
	}
	b := img.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), img, b.Min, draw.Src)
	return out, nil
}

func diffPixels(older, newer *image.NRGBA, tolerance int, drawn bool) pixelDiff {
	w, h := newer.Rect.Dx(), newer.Rect.Dy()
	d := pixelDiff{Pixels: w * h}
	cols, rows := (w+regionCell-1)/regionCell, (h+regionCell-1)/regionCell
	cells := make([]bool, cols*rows)
	if drawn {
		d.Image = image.NewNRGBA(image.Rect(0, 0, w, h))
	}
	for y := range h {
		a, b := older.Pix[y*older.Stride:], newer.Pix[y*newer.Stride:]
		for x := range w {
			i, changed := x*4, false
			for c := range 4 {
				if delta := int(a[i+c]) - int(b[i+c]); delta > tolerance || -delta > tolerance {
					changed = true
					break
				}
			}
			if changed {
				d.Changed++
				cells[(y/regionCell)*cols+x/regionCell] = true
			}
			if d.Image == nil {
				continue
			}
			o := d.Image.Pix[y*d.Image.Stride+i:]
			if changed {
				o[0], o[1], o[2], o[3] = 255, 0, 0, 255
				continue
			}
			grey := (299*int(b[i]) + 587*int(b[i+1]) + 114*int(b[i+2])) / 1000
			v := uint8(255 - (255-grey)/4)
			o[0], o[1], o[2], o[3] = v, v, v, 255
		}
	}
	d.Regions = cellRegions(cells, cols, rows, w, h)
	return d
}

func cellRegions(cells []bool, cols, rows, w, h int) []image.Rectangle {
	seen := make([]bool, len(cells))
	var regions []image.Rectangle
	for start, changed := range cells {
		if !changed || seen[start] {
			continue
		}
		seen[start] = true
		bounds := image.Rectangle{}
		queue := []int{start}
		for len(queue) > 0 {
			cell := queue[0]
			queue = queue[1:]
			cx, cy := cell%cols, cell/cols
			r := image.Rect(cx*regionCell, cy*regionCell, min((cx+1)*regionCell, w), min((cy+1)*regionCell, h))
			if bounds.Empty() {
				bounds = r
			} else {
				bounds = bounds.Union(r)
			}
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					nx, ny := cx+dx, cy+dy
					if nx < 0 || ny < 0 || nx >= cols || ny >= rows {
						continue
					}
					if next := ny*cols + nx; cells[next] && !seen[next] {
						seen[next] = true
						queue = append(queue, next)
					}
				}
			}
		}
		regions = append(regions, bounds)
	}
	slices.SortFunc(regions, func(a, b image.Rectangle) int {
		return b.Dx()*b.Dy() - a.Dx()*a.Dy()
	})
	if len(regions) > maxRegions {
		regions = regions[:maxRegions]
	}
	return regions
}

func cssRects(regions []image.Rectangle, pixelScale float64) []Rect {
	out := make([]Rect, 0, len(regions))
	for _, r := range regions {
		out = append(out, Rect{X: float64(r.Min.X) / pixelScale, Y: float64(r.Min.Y) / pixelScale,
			Width: float64(r.Dx()) / pixelScale, Height: float64(r.Dy()) / pixelScale})
	}
	return out
}

func shrink(src *image.NRGBA, tw, th int) *image.NRGBA {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, tw, th))
	for y := range th {
		y0 := y * h / th
		y1 := max((y+1)*h/th, y0+1)
		for x := range tw {
			x0 := x * w / tw
			x1 := max((x+1)*w/tw, x0+1)
			var sum [4]int
			n := 0
			for sy := y0; sy < y1; sy++ {
				row := src.Pix[sy*src.Stride:]
				for sx := x0; sx < x1; sx++ {
					for c := range 4 {
						sum[c] += int(row[sx*4+c])
					}
					n++
				}
			}
			o := dst.Pix[y*dst.Stride+x*4:]
			for c := range 4 {
				o[c] = uint8(sum[c] / n)
			}
		}
	}
	return dst
}

const (
	sheetThumbWidth = 480
	sheetMaxHeight  = 7200
	sheetGap        = 8
)

func contactSheet(frames []*image.NRGBA, changed [][]image.Rectangle) (*image.NRGBA, int) {
	n := len(frames)
	cols := min(n, 3)
	rows := (n + cols - 1) / cols
	w, h := frames[0].Rect.Dx(), frames[0].Rect.Dy()
	scale := min(1, float64(sheetThumbWidth)/float64(w))
	if limit := float64(sheetMaxHeight/rows-sheetGap) / float64(h); scale > limit {
		scale = limit
	}
	tw, th := max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))
	sheet := image.NewNRGBA(image.Rect(0, 0, cols*tw+(cols+1)*sheetGap, rows*th+(rows+1)*sheetGap))
	draw.Draw(sheet, sheet.Bounds(), image.NewUniform(color.NRGBA{51, 51, 51, 255}), image.Point{}, draw.Src)
	red := color.NRGBA{255, 0, 0, 255}
	for i, frame := range frames {
		x0, y0 := sheetGap+(i%cols)*(tw+sheetGap), sheetGap+(i/cols)*(th+sheetGap)
		thumb := frame
		if tw != w || th != h {
			thumb = shrink(frame, tw, th)
		}
		draw.Draw(sheet, image.Rect(x0, y0, x0+tw, y0+th), thumb, image.Point{}, draw.Src)
		for _, r := range changed[i] {
			box := image.Rect(x0+int(float64(r.Min.X)*scale), y0+int(float64(r.Min.Y)*scale),
				x0+int(float64(r.Max.X)*scale), y0+int(float64(r.Max.Y)*scale))
			for _, edge := range []image.Rectangle{
				image.Rect(box.Min.X, box.Min.Y, box.Max.X, box.Min.Y+2), image.Rect(box.Min.X, box.Max.Y-2, box.Max.X, box.Max.Y),
				image.Rect(box.Min.X, box.Min.Y, box.Min.X+2, box.Max.Y), image.Rect(box.Max.X-2, box.Min.Y, box.Max.X, box.Max.Y),
			} {
				draw.Draw(sheet, edge.Intersect(image.Rect(x0, y0, x0+tw, y0+th)), image.NewUniform(red), image.Point{}, draw.Src)
			}
		}
	}
	return sheet, cols
}

func encodeImage(img image.Image) ([]byte, string, error) {
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		return nil, "", err
	}
	if data.Len() <= jpegAbove {
		return data.Bytes(), "image/png", nil
	}
	data.Reset()
	if err := jpeg.Encode(&data, img, &jpeg.Options{Quality: 85}); err != nil {
		return nil, "", err
	}
	return data.Bytes(), "image/jpeg", nil
}
