package documents

import (
	"bytes"
	"image"
	"image/color/palette"
	"math/rand/v2"
	"testing"

	"golang.org/x/image/draw"
)

func TestCatmullRomGivesTheSamePixelsAsXImageDraw(t *testing.T) {
	random := rand.New(rand.NewPCG(7, 11))
	fill := func(b []byte) {
		for i := range b {
			b[i] = byte(random.IntN(256))
		}
	}
	bounds := image.Rect(3, 5, 160, 216)
	rgba, nrgba, gray := image.NewRGBA(bounds), image.NewNRGBA(bounds), image.NewGray(bounds)
	fill(rgba.Pix)
	fill(nrgba.Pix)
	fill(gray.Pix)
	paletted := image.NewPaletted(bounds, palette.Plan9)
	for i := range paletted.Pix {
		paletted.Pix[i] = byte(random.IntN(len(palette.Plan9)))
	}
	pictures := map[string]image.Image{"RGBA": rgba, "NRGBA": nrgba, "Gray": gray, "Paletted": paletted,
		"RGBA part": rgba.SubImage(image.Rect(10, 20, 150, 200))}
	for _, ratio := range []image.YCbCrSubsampleRatio{image.YCbCrSubsampleRatio444, image.YCbCrSubsampleRatio422,
		image.YCbCrSubsampleRatio420, image.YCbCrSubsampleRatio440, image.YCbCrSubsampleRatio411} {
		ycbcr := image.NewYCbCr(bounds, ratio)
		fill(ycbcr.Y)
		fill(ycbcr.Cb)
		fill(ycbcr.Cr)
		pictures[ratio.String()] = ycbcr
	}
	for name, picture := range pictures {
		for _, size := range []image.Point{{78, 105}, {41, 200}, {157, 37}, {20, 2}, {1, 1}} {
			want := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
			draw.CatmullRom.Scale(want, want.Bounds(), picture, picture.Bounds(), draw.Src, nil)
			got := image.NewRGBA(want.Rect)
			catmullRom(got, picture)
			if !bytes.Equal(got.Pix, want.Pix) {
				i := 0
				for got.Pix[i] == want.Pix[i] {
					i++
				}
				t.Fatalf("%s to %v: byte %d is %d, x/image/draw gives %d", name, size, i, got.Pix[i], want.Pix[i])
			}
		}
	}
}
