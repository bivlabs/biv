package attachments

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func samplePNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 4, 3))
	for y := range 3 {
		for x := range 4 {
			img.Set(x, y, color.Black)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sampleJPEGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 12))
	for y := range 12 {
		for x := range 16 {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x * 16), G: uint8(y * 20), B: 90, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func encodeUncompressedPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func fakePNGHeader(width, height uint32) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], width)
	binary.BigEndian.PutUint32(ihdr[4:8], height)
	ihdr[8] = 8
	ihdr[9] = 6
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(ihdr)))
	buf.Write(lenBuf[:])
	buf.WriteString("IHDR")
	buf.Write(ihdr)
	crc := crc32.NewIEEE()
	crc.Write([]byte("IHDR"))
	crc.Write(ihdr)
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], crc.Sum32())
	buf.Write(crcBuf[:])
	return buf.Bytes()
}

func TestFromBytesMatchesReadWithoutAPath(t *testing.T) {
	data := samplePNGBytes(t)
	path := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	fromDisk, err := Read(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	fromMem, err := FromBytes(data)
	if err != nil {
		t.Fatal(err)
	}
	if fromMem.Ref.Name != "" {
		t.Fatalf("FromBytes kept a name %q, want empty", fromMem.Ref.Name)
	}
	fromMem.Ref.Name = fromDisk.Ref.Name
	if fromMem.Ref != fromDisk.Ref || !bytes.Equal(fromMem.Data, fromDisk.Data) {
		t.Fatalf("FromBytes ref/data mismatch: got %+v, want %+v", fromMem.Ref, fromDisk.Ref)
	}
	for _, bad := range [][]byte{
		nil,
		[]byte("not an image"),
		bytes.Repeat([]byte{0}, protocol.MaxImageBytes+1),
		bytes.Repeat([]byte{0}, MaxInputBytes+1),
	} {
		if _, err := FromBytes(bad); !errors.Is(err, protocol.ErrInvalid) {
			t.Fatalf("FromBytes(%d bytes) err = %v, want ErrInvalid", len(bad), err)
		}
	}
}

func TestExactBytesPreservedForValidPNGAndJPEG(t *testing.T) {
	for _, tc := range []struct {
		name      string
		data      []byte
		mediaType string
	}{
		{"png", samplePNGBytes(t), "image/png"},
		{"jpeg", sampleJPEGBytes(t), "image/jpeg"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := FromBytes(tc.data)
			if err != nil {
				t.Fatalf("FromBytes(%s): %v", tc.name, err)
			}
			if got.Ref.MediaType != tc.mediaType {
				t.Fatalf("media_type = %q, want %q", got.Ref.MediaType, tc.mediaType)
			}
			if !bytes.Equal(got.Data, tc.data) {
				t.Fatalf("valid %s input bytes were modified", tc.name)
			}
			if err := got.Ref.Verify(got.Data); err != nil {
				t.Fatalf("Ref.Verify failed: %v", err)
			}
		})
	}
}

func TestOversizedOpaquePNGOptimizedToValidJPEG(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1600, 1400))
	for y := range 1400 {
		for x := range 1600 {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((x * 3) & 0xff),
				G: uint8((y * 5) & 0xff),
				B: uint8((x + y) & 0xff),
				A: 255,
			})
		}
	}
	raw := encodeUncompressedPNG(t, img)
	if len(raw) <= protocol.MaxImageBytes {
		t.Fatalf("test fixture must exceed protocol.MaxImageBytes (%d), got %d", protocol.MaxImageBytes, len(raw))
	}

	path := filepath.Join(t.TempDir(), "large.png")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Read(t.Context(), path)
	if err != nil {
		t.Fatalf("Read(oversized opaque PNG): %v", err)
	}
	if got.Ref.MediaType != "image/jpeg" {
		t.Fatalf("media_type = %q, want image/jpeg", got.Ref.MediaType)
	}
	if len(got.Data) > protocol.MaxImageBytes {
		t.Fatalf("optimized bytes = %d, exceeds %d", len(got.Data), protocol.MaxImageBytes)
	}
	if err := got.Ref.Verify(got.Data); err != nil {
		t.Fatalf("Ref.Verify failed: %v", err)
	}
}

func TestOversizedDimensionsDownscaled(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 8192, 16))
	for y := range 16 {
		for x := range 8192 {
			img.SetRGBA(x, y, color.RGBA{R: 40, G: 120, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	got, err := FromBytes(buf.Bytes())
	if err != nil {
		t.Fatalf("FromBytes(8192x16): %v", err)
	}
	if got.Ref.Width != maxOptimizedDimension || got.Ref.Height != 4 {
		t.Fatalf("got dimensions %dx%d, want %dx4", got.Ref.Width, got.Ref.Height, maxOptimizedDimension)
	}
	if err := got.Ref.Verify(got.Data); err != nil {
		t.Fatalf("Ref.Verify failed: %v", err)
	}
}

func TestPreDecodeBoundsRejectPathologicalDimensions(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h uint32
	}{
		{"edge_over_limit", 20000, 100},
		{"pixels_over_limit", 10000, 10000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bomb := fakePNGHeader(tc.w, tc.h)
			_, err := FromBytes(bomb)
			if !errors.Is(err, protocol.ErrInvalid) {
				t.Fatalf("FromBytes(%dx%d) err = %v, want protocol.ErrInvalid", tc.w, tc.h, err)
			}
			if !strings.Contains(err.Error(), "safe decode limits") {
				t.Fatalf("expected pre-decode guard message, got: %v", err)
			}
		})
	}
}

func TestStaticGIFConvertedAndAnimatedGIFRejected(t *testing.T) {
	t.Run("static_opaque_gif", func(t *testing.T) {
		palette := color.Palette{color.RGBA{R: 20, G: 60, B: 180, A: 255}, color.White}
		frame := image.NewPaletted(image.Rect(0, 0, 16, 12), palette)
		var buf bytes.Buffer
		if err := gif.Encode(&buf, frame, nil); err != nil {
			t.Fatal(err)
		}
		got, err := FromBytes(buf.Bytes())
		if err != nil {
			t.Fatalf("FromBytes(static opaque GIF): %v", err)
		}
		if got.Ref.MediaType != "image/jpeg" {
			t.Fatalf("media_type = %q, want image/jpeg", got.Ref.MediaType)
		}
		if err := got.Ref.Verify(got.Data); err != nil {
			t.Fatalf("Ref.Verify failed: %v", err)
		}
	})

	t.Run("static_transparent_gif", func(t *testing.T) {
		palette := color.Palette{color.RGBA{R: 0, G: 0, B: 0, A: 0}, color.RGBA{R: 220, G: 30, B: 30, A: 255}}
		frame := image.NewPaletted(image.Rect(0, 0, 16, 12), palette)
		frame.SetColorIndex(0, 0, 0)
		frame.SetColorIndex(1, 1, 1)
		var buf bytes.Buffer
		if err := gif.Encode(&buf, frame, nil); err != nil {
			t.Fatal(err)
		}
		got, err := FromBytes(buf.Bytes())
		if err != nil {
			t.Fatalf("FromBytes(static transparent GIF): %v", err)
		}
		if got.Ref.MediaType != "image/png" {
			t.Fatalf("media_type = %q, want image/png to preserve transparency", got.Ref.MediaType)
		}
		decoded, _, err := image.Decode(bytes.NewReader(got.Data))
		if err != nil {
			t.Fatal(err)
		}
		if !hasTransparency(decoded) {
			t.Fatalf("expected transparency to be preserved in converted static GIF")
		}
		if err := got.Ref.Verify(got.Data); err != nil {
			t.Fatalf("Ref.Verify failed: %v", err)
		}
	})

	t.Run("animated_gif_rejected", func(t *testing.T) {
		palette := color.Palette{color.Black, color.White}
		f1 := image.NewPaletted(image.Rect(0, 0, 8, 8), palette)
		f2 := image.NewPaletted(image.Rect(0, 0, 8, 8), palette)
		var buf bytes.Buffer
		if err := gif.EncodeAll(&buf, &gif.GIF{
			Image: []*image.Paletted{f1, f2},
			Delay: []int{10, 10},
		}); err != nil {
			t.Fatal(err)
		}
		_, err := FromBytes(buf.Bytes())
		if !errors.Is(err, protocol.ErrInvalid) {
			t.Fatalf("FromBytes(animated GIF) err = %v, want protocol.ErrInvalid", err)
		}
		if !strings.Contains(err.Error(), "animated GIF") {
			t.Fatalf("expected animated GIF policy message, got: %v", err)
		}
	})
}

func TestTransparentOversizedPNGPreservesTransparency(t *testing.T) {
	t.Run("hidden colors do not bleed when resized", func(t *testing.T) {
		src := image.NewNRGBA(image.Rect(0, 0, 8192, 1))
		for x := range 8192 {
			pixel := color.NRGBA{R: 255, A: 255}
			if x%2 != 0 {
				pixel = color.NRGBA{B: 255}
			}
			src.SetNRGBA(x, 0, pixel)
		}
		var input bytes.Buffer
		if err := png.Encode(&input, src); err != nil {
			t.Fatal(err)
		}
		file, err := FromBytes(input.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := png.Decode(bytes.NewReader(file.Data))
		if err != nil {
			t.Fatal(err)
		}
		if decoded.Bounds().Dx() != 2048 {
			t.Fatalf("image was not resized: %v", decoded.Bounds())
		}
		for x := range decoded.Bounds().Dx() {
			got := color.NRGBAModel.Convert(decoded.At(x, 0)).(color.NRGBA)
			if got != (color.NRGBA{R: 255, A: 128}) {
				t.Fatalf("hidden transparent color bled into pixel %d: %+v", x, got)
			}
		}
	})
	img := image.NewNRGBA(image.Rect(0, 0, 1600, 1400))
	for y := range 1400 {
		for x := range 1600 {
			a := uint8(255)
			if x < 100 && y < 100 {
				a = 0
			}
			img.SetNRGBA(x, y, color.NRGBA{R: 30, G: 140, B: 210, A: a})
		}
	}
	raw := encodeUncompressedPNG(t, img)
	if len(raw) <= protocol.MaxImageBytes {
		t.Fatalf("test fixture must exceed protocol.MaxImageBytes (%d), got %d", protocol.MaxImageBytes, len(raw))
	}

	got, err := FromBytes(raw)
	if err != nil {
		t.Fatalf("FromBytes(oversized transparent PNG): %v", err)
	}
	if got.Ref.MediaType != "image/png" {
		t.Fatalf("media_type = %q, want image/png to preserve alpha", got.Ref.MediaType)
	}
	if len(got.Data) > protocol.MaxImageBytes {
		t.Fatalf("optimized bytes = %d, exceeds %d", len(got.Data), protocol.MaxImageBytes)
	}
	decoded, _, err := image.Decode(bytes.NewReader(got.Data))
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, cornerAlpha := decoded.At(0, 0).RGBA()
	if cornerAlpha != 0 {
		t.Fatalf("top-left transparent pixel alpha = %d, want 0", cornerAlpha)
	}
	if err := got.Ref.Verify(got.Data); err != nil {
		t.Fatalf("Ref.Verify failed: %v", err)
	}
}

func TestOrientationPreservedAsEncoded(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2400, 1200))
	for y := range 1200 {
		for x := range 2400 {
			if x < 1200 && y < 600 {
				img.SetRGBA(x, y, color.RGBA{R: 240, G: 20, B: 20, A: 255})
			} else {
				img.SetRGBA(x, y, color.RGBA{R: 20, G: 40, B: 230, A: 255})
			}
		}
	}
	raw := encodeUncompressedPNG(t, img)
	if len(raw) <= protocol.MaxImageBytes {
		t.Fatalf("test fixture must exceed protocol.MaxImageBytes (%d), got %d", protocol.MaxImageBytes, len(raw))
	}

	got, err := FromBytes(raw)
	if err != nil {
		t.Fatalf("FromBytes(landscape PNG): %v", err)
	}
	if got.Ref.Width != maxOptimizedDimension || got.Ref.Height != 1024 {
		t.Fatalf("got dimensions %dx%d, want %dx1024 (landscape preserved)", got.Ref.Width, got.Ref.Height, maxOptimizedDimension)
	}
	decoded, _, err := image.Decode(bytes.NewReader(got.Data))
	if err != nil {
		t.Fatal(err)
	}
	rTL, _, bTL, _ := decoded.At(10, 10).RGBA()
	rBR, _, bBR, _ := decoded.At(got.Ref.Width-10, got.Ref.Height-10).RGBA()
	if rTL <= bTL || bBR <= rBR {
		t.Fatalf("orientation flipped: top-left=(r:%d,b:%d) bottom-right=(r:%d,b:%d)", rTL, bTL, rBR, bBR)
	}
}

func solidVP8L(w, h int, c color.NRGBA) []byte {
	alphaUsed := uint32(0)
	if c.A < 255 {
		alphaUsed = 1
	}
	header := uint32(w-1) | (uint32(h-1) << 14) | (alphaUsed << 28)

	var bits []byte
	var cur byte
	var nbits uint
	writeBits := func(val uint32, n uint) {
		for range n {
			if val&1 != 0 {
				cur |= 1 << nbits
			}
			val >>= 1
			nbits++
			if nbits == 8 {
				bits = append(bits, cur)
				cur, nbits = 0, 0
			}
		}
	}
	writeBits(0, 1)
	writeBits(0, 1)
	writeBits(0, 1)
	for _, sym := range []uint32{uint32(c.G), uint32(c.R), uint32(c.B), uint32(c.A), 0} {
		writeBits(1, 1)
		writeBits(0, 1)
		writeBits(1, 1)
		writeBits(sym, 8)
	}
	if nbits > 0 {
		bits = append(bits, cur)
	}

	var payload bytes.Buffer
	payload.WriteByte(0x2f)
	var hdr [4]byte
	binary.LittleEndian.PutUint32(hdr[:], header)
	payload.Write(hdr[:])
	payload.Write(bits)
	return payload.Bytes()
}

func wrapRIFFWebP(chunks ...struct {
	fourCC string
	data   []byte
}) []byte {
	var body bytes.Buffer
	body.WriteString("WEBP")
	for _, ch := range chunks {
		body.WriteString(ch.fourCC)
		var sz [4]byte
		binary.LittleEndian.PutUint32(sz[:], uint32(len(ch.data)))
		body.Write(sz[:])
		body.Write(ch.data)
		if len(ch.data)%2 == 1 {
			body.WriteByte(0)
		}
	}
	var out bytes.Buffer
	out.WriteString("RIFF")
	var total [4]byte
	binary.LittleEndian.PutUint32(total[:], uint32(body.Len()))
	out.Write(total[:])
	out.Write(body.Bytes())
	return out.Bytes()
}

func TestWebPStaticOpaqueAndTransparent(t *testing.T) {
	t.Run("static_opaque_webp", func(t *testing.T) {
		raw := wrapRIFFWebP(struct {
			fourCC string
			data   []byte
		}{"VP8L", solidVP8L(8, 6, color.NRGBA{R: 30, G: 120, B: 210, A: 255})})
		got, err := FromBytes(raw)
		if err != nil {
			t.Fatalf("FromBytes(static opaque WebP): %v", err)
		}
		if got.Ref.MediaType != "image/jpeg" || got.Ref.Width != 8 || got.Ref.Height != 6 {
			t.Fatalf("got %s %dx%d, want image/jpeg 8x6", got.Ref.MediaType, got.Ref.Width, got.Ref.Height)
		}
		if err := got.Ref.Verify(got.Data); err != nil {
			t.Fatalf("Ref.Verify failed: %v", err)
		}
	})

	t.Run("static_transparent_webp", func(t *testing.T) {
		raw := wrapRIFFWebP(struct {
			fourCC string
			data   []byte
		}{"VP8L", solidVP8L(8, 6, color.NRGBA{R: 30, G: 120, B: 210, A: 0})})
		got, err := FromBytes(raw)
		if err != nil {
			t.Fatalf("FromBytes(static transparent WebP): %v", err)
		}
		if got.Ref.MediaType != "image/png" || got.Ref.Width != 8 || got.Ref.Height != 6 {
			t.Fatalf("got %s %dx%d, want image/png 8x6", got.Ref.MediaType, got.Ref.Width, got.Ref.Height)
		}
		decoded, _, err := image.Decode(bytes.NewReader(got.Data))
		if err != nil {
			t.Fatal(err)
		}
		if !hasTransparency(decoded) {
			t.Fatalf("expected transparency to be preserved for static transparent WebP")
		}
		if err := got.Ref.Verify(got.Data); err != nil {
			t.Fatalf("Ref.Verify failed: %v", err)
		}
	})
}

func TestAnimatedWebPRejected(t *testing.T) {
	vp8x := make([]byte, 10)
	vp8x[0] = 0x02
	vp8x[4] = 7
	vp8x[7] = 5

	anim := make([]byte, 6)
	raw := wrapRIFFWebP(
		struct {
			fourCC string
			data   []byte
		}{"VP8X", vp8x},
		struct {
			fourCC string
			data   []byte
		}{"ANIM", anim},
		struct {
			fourCC string
			data   []byte
		}{"VP8L", solidVP8L(8, 6, color.NRGBA{R: 10, G: 20, B: 30, A: 255})},
	)
	_, err := FromBytes(raw)
	if !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("FromBytes(animated WebP) err = %v, want protocol.ErrInvalid", err)
	}
	if !strings.Contains(err.Error(), "animated WebP") {
		t.Fatalf("expected animated WebP rejection message, got: %v", err)
	}
}

func TestPreDecodeBoundsRejectPathologicalWebP(t *testing.T) {
	raw := wrapRIFFWebP(struct {
		fourCC string
		data   []byte
	}{"VP8L", solidVP8L(16384, 16384, color.NRGBA{R: 1, G: 2, B: 3, A: 255})})
	_, err := FromBytes(raw)
	if !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("FromBytes(16384x16384 WebP) err = %v, want protocol.ErrInvalid", err)
	}
	if !strings.Contains(err.Error(), "safe decode limits") {
		t.Fatalf("expected pre-decode guard error, got: %v", err)
	}
}

func injectAPP1(jpegBytes, payload []byte) []byte {
	var out bytes.Buffer
	out.Write(jpegBytes[:2])
	out.Write([]byte{0xFF, 0xE1})
	var segLen [2]byte
	binary.BigEndian.PutUint16(segLen[:], uint16(len(payload)+2))
	out.Write(segLen[:])
	out.Write(payload)
	out.Write(jpegBytes[2:])
	return out.Bytes()
}

func buildEXIFOrientationPayload(order binary.ByteOrder, orientation uint16) []byte {
	var buf bytes.Buffer
	buf.WriteString("Exif\x00\x00")
	if order == binary.LittleEndian {
		buf.WriteString("II")
	} else {
		buf.WriteString("MM")
	}
	var b2 [2]byte
	var b4 [4]byte
	order.PutUint16(b2[:], 42)
	buf.Write(b2[:])
	order.PutUint32(b4[:], 8)
	buf.Write(b4[:])
	order.PutUint16(b2[:], 1)
	buf.Write(b2[:])
	order.PutUint16(b2[:], 0x0112)
	buf.Write(b2[:])
	order.PutUint16(b2[:], 3)
	buf.Write(b2[:])
	order.PutUint32(b4[:], 1)
	buf.Write(b4[:])
	order.PutUint16(b2[:], orientation)
	buf.Write(b2[:])
	buf.Write([]byte{0, 0})
	return buf.Bytes()
}

func dominantCornerColor(img image.Image, x, y int) string {
	r, g, b, _ := img.At(x, y).RGBA()
	r8, g8, b8 := r>>8, g>>8, b>>8
	switch {
	case r8 > 170 && g8 > 170 && b8 < 100:
		return "Y"
	case r8 > 170 && g8 < 100 && b8 < 100:
		return "R"
	case g8 > 170 && r8 < 100 && b8 < 100:
		return "G"
	case b8 > 170 && r8 < 100 && g8 < 100:
		return "B"
	default:
		return "?"
	}
}

func TestJPEGEXIFOrientationsAllEight(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 32, 16))
	for y := range 16 {
		for x := range 32 {
			var c color.RGBA
			switch {
			case x < 16 && y < 8:
				c = color.RGBA{R: 240, G: 10, B: 10, A: 255}
			case x >= 16 && y < 8:
				c = color.RGBA{R: 10, G: 240, B: 10, A: 255}
			case x < 16 && y >= 8:
				c = color.RGBA{R: 10, G: 10, B: 240, A: 255}
			default:
				c = color.RGBA{R: 240, G: 240, B: 10, A: 255}
			}
			src.SetRGBA(x, y, c)
		}
	}
	var baseBuf bytes.Buffer
	if err := jpeg.Encode(&baseBuf, src, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	baseJPEG := baseBuf.Bytes()

	cases := []struct {
		orient   uint16
		wantW    int
		wantH    int
		wantQuad string
	}{
		{1, 32, 16, "RGBY"},
		{2, 32, 16, "GRYB"},
		{3, 32, 16, "YBGR"},
		{4, 32, 16, "BYRG"},
		{5, 16, 32, "RBGY"},
		{6, 16, 32, "BRYG"},
		{7, 16, 32, "YGBR"},
		{8, 16, 32, "GYRB"},
	}

	for _, endian := range []struct {
		name  string
		order binary.ByteOrder
	}{
		{"LE", binary.LittleEndian},
		{"BE", binary.BigEndian},
	} {
		for _, tc := range cases {
			t.Run(endian.name+"_"+string(rune('0'+tc.orient)), func(t *testing.T) {
				raw := injectAPP1(baseJPEG, buildEXIFOrientationPayload(endian.order, tc.orient))
				got, err := FromBytes(raw)
				if err != nil {
					t.Fatalf("FromBytes(orient=%d): %v", tc.orient, err)
				}
				if tc.orient == 1 && !bytes.Equal(got.Data, raw) {
					t.Fatalf("orientation 1 must preserve exact original bytes")
				}
				if got.Ref.Width != tc.wantW || got.Ref.Height != tc.wantH {
					t.Fatalf("dimensions = %dx%d, want %dx%d", got.Ref.Width, got.Ref.Height, tc.wantW, tc.wantH)
				}
				if err := got.Ref.Verify(got.Data); err != nil {
					t.Fatalf("Ref.Verify failed: %v", err)
				}
				decoded, _, err := image.Decode(bytes.NewReader(got.Data))
				if err != nil {
					t.Fatal(err)
				}
				w, h := got.Ref.Width, got.Ref.Height
				gotQuad := dominantCornerColor(decoded, 2, 2) +
					dominantCornerColor(decoded, w-3, 2) +
					dominantCornerColor(decoded, 2, h-3) +
					dominantCornerColor(decoded, w-3, h-3)
				if gotQuad != tc.wantQuad {
					t.Fatalf("quadrants = %q, want %q", gotQuad, tc.wantQuad)
				}
			})
		}
	}
}

func TestMalformedEXIFHandledSafely(t *testing.T) {
	baseJPEG := sampleJPEGBytes(t)
	malformedPayloads := []struct {
		name    string
		payload []byte
	}{
		{"truncated_header", []byte("Exif\x00\x00II")},
		{"bad_endianness", []byte("Exif\x00\x00XX\x00\x2a\x00\x00\x00\x08\x00\x00")},
		{"bad_tiff_magic", []byte("Exif\x00\x00II\x99\x00\x08\x00\x00\x00\x00\x00")},
		{"oob_ifd0_offset", []byte("Exif\x00\x00II\x2a\x00\xff\xff\xff\x7f\x00\x00")},
		{"huge_entry_count", []byte("Exif\x00\x00II\x2a\x00\x08\x00\x00\x00\xff\xff")},
		{"out_of_range_orientation", buildEXIFOrientationPayload(binary.LittleEndian, 99)},
	}
	for _, tc := range malformedPayloads {
		t.Run(tc.name, func(t *testing.T) {
			raw := injectAPP1(baseJPEG, tc.payload)
			if orient := jpegEXIFOrientation(raw); orient != 1 {
				t.Fatalf("jpegEXIFOrientation(%s) = %d, want 1", tc.name, orient)
			}
			got, err := FromBytes(raw)
			if err != nil {
				t.Fatalf("FromBytes(%s) failed: %v", tc.name, err)
			}
			if !bytes.Equal(got.Data, raw) {
				t.Fatalf("valid JPEG with ignored malformed EXIF should preserve exact bytes")
			}
		})
	}
}
