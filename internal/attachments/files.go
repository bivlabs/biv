package attachments

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"syscall"

	_ "golang.org/x/image/webp"

	"github.com/bivlabs/biv/internal/protocol"
)

const (
	MaxInputBytes = 25 << 20

	maxDecodeDimension = 16000
	maxDecodePixels    = 50_000_000

	maxOptimizedDimension = 2048
)

type File struct {
	Ref  protocol.ImageRef
	Data []byte
}

var (
	ErrTooLarge = errors.New("image too large")
	ErrAnimated = errors.New("animated image")
)

type refusal struct {
	error
	kind error
}

func (r refusal) Unwrap() []error { return []error{r.error, r.kind} }

func sizeRefusal(n int64) error {
	err := fmt.Errorf("%w: image must be a regular file at most 25 MiB", protocol.ErrInvalid)
	if n > MaxInputBytes {
		return refusal{err, ErrTooLarge}
	}
	return err
}

func Read(ctx context.Context, path string) (File, error) {
	return readFile(ctx, path, os.OpenFile)
}

func readFile(ctx context.Context, path string, open func(string, int, os.FileMode) (*os.File, error)) (_ File, err error) {
	if err := ctx.Err(); err != nil {
		return File{}, err
	}
	file, err := open(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return File{}, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return File{}, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > MaxInputBytes {
		return File{}, sizeRefusal(info.Size())
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxInputBytes+1))
	if err != nil {
		return File{}, err
	}
	if err := ctx.Err(); err != nil {
		return File{}, err
	}
	return fromBytes(filepath.Base(path), data)
}

func FromBytes(data []byte) (File, error) {
	return fromBytes("", data)
}

func fromBytes(name string, data []byte) (File, error) {
	if len(data) == 0 || len(data) > MaxInputBytes {
		return File{}, sizeRefusal(int64(len(data)))
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return File{}, fmt.Errorf("%w: unreadable PNG, JPEG, GIF, or WebP image", protocol.ErrInvalid)
	}
	if format != "png" && format != "jpeg" && format != "gif" && format != "webp" {
		return File{}, fmt.Errorf("%w: unsupported image format %q", protocol.ErrInvalid, format)
	}
	if err := checkDecodeBounds(config.Width, config.Height); err != nil {
		return File{}, err
	}
	switch format {
	case "gif":
		frames, err := gifFrameCount(data)
		if err != nil {
			return File{}, fmt.Errorf("%w: unreadable GIF image: %v", protocol.ErrInvalid, err)
		}
		if frames > 1 {
			return File{}, refusal{fmt.Errorf("%w: animated GIF images are not supported", protocol.ErrInvalid), ErrAnimated}
		}
	case "webp":
		animated, err := isAnimatedWebP(data)
		if err != nil {
			return File{}, fmt.Errorf("%w: unreadable WebP image: %v", protocol.ErrInvalid, err)
		}
		if animated {
			return File{}, refusal{fmt.Errorf("%w: animated WebP images are not supported", protocol.ErrInvalid), ErrAnimated}
		}
	}

	orientation := 1
	if format == "jpeg" {
		orientation = jpegEXIFOrientation(data)
	}

	if (format == "png" || (format == "jpeg" && orientation == 1)) && len(data) <= protocol.MaxImageBytes {
		ref := buildRef(name, "image/"+format, data, config.Width, config.Height)
		if ref.Validate() == nil {
			if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
				return File{}, fmt.Errorf("%w: incomplete image: %v", protocol.ErrInvalid, err)
			}
			return File{Ref: ref, Data: data}, nil
		}
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return File{}, fmt.Errorf("%w: incomplete image: %v", protocol.ErrInvalid, err)
	}
	if orientation > 1 {
		img = applyOrientation(img, orientation)
	}
	encoded, mediaType, width, height, err := optimizeImage(img)
	if err != nil {
		return File{}, err
	}
	ref := buildRef(name, mediaType, encoded, width, height)
	if err := ref.Verify(encoded); err != nil {
		return File{}, fmt.Errorf("%w: optimized image failed verification: %v", protocol.ErrInvalid, err)
	}
	return File{Ref: ref, Data: encoded}, nil
}

func checkDecodeBounds(width, height int) error {
	if width < 1 || height < 1 || width > maxDecodeDimension || height > maxDecodeDimension ||
		int64(width)*int64(height) > maxDecodePixels {
		return refusal{fmt.Errorf("%w: image dimensions %dx%d exceed safe decode limits", protocol.ErrInvalid, width, height), ErrTooLarge}
	}
	return nil
}

func buildRef(name, mediaType string, data []byte, width, height int) protocol.ImageRef {
	return protocol.ImageRef{
		ID:        fmt.Sprintf("%x", sha256.Sum256(data)),
		Name:      name,
		MediaType: mediaType,
		Bytes:     len(data),
		Width:     width,
		Height:    height,
	}
}

func optimizeImage(src image.Image) (data []byte, mediaType string, width, height int, err error) {
	if hasTransparency(src) {
		encoder := png.Encoder{CompressionLevel: png.BestCompression}
		for _, limit := range []int{maxOptimizedDimension, 1600, 1280, 1024, 768, 512} {
			candidate := resizeToFit(src, limit)
			var buf bytes.Buffer
			if err := encoder.Encode(&buf, candidate); err != nil {
				return nil, "", 0, 0, fmt.Errorf("%w: encode PNG: %v", protocol.ErrInvalid, err)
			}
			if buf.Len() <= protocol.MaxImageBytes {
				b := candidate.Bounds()
				return buf.Bytes(), "image/png", b.Dx(), b.Dy(), nil
			}
		}
		return nil, "", 0, 0, refusal{fmt.Errorf("%w: transparent image exceeds %d MiB after optimization", protocol.ErrInvalid, protocol.MaxImageBytes>>20), ErrTooLarge}
	}

	steps := []struct {
		maxDim    int
		qualities []int
	}{
		{maxOptimizedDimension, []int{88, 78, 68, 58, 48}},
		{1600, []int{78, 65, 50}},
		{1280, []int{72, 58, 45}},
		{1024, []int{65, 50}},
	}
	for _, step := range steps {
		candidate := resizeToFit(src, step.maxDim)
		b := candidate.Bounds()
		for _, q := range step.qualities {
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, candidate, &jpeg.Options{Quality: q}); err != nil {
				return nil, "", 0, 0, fmt.Errorf("%w: encode JPEG: %v", protocol.ErrInvalid, err)
			}
			if buf.Len() <= protocol.MaxImageBytes {
				return buf.Bytes(), "image/jpeg", b.Dx(), b.Dy(), nil
			}
		}
	}
	return nil, "", 0, 0, refusal{fmt.Errorf("%w: image exceeds %d MiB after optimization", protocol.ErrInvalid, protocol.MaxImageBytes>>20), ErrTooLarge}
}

func hasTransparency(img image.Image) bool {
	if opaque, ok := img.(interface{ Opaque() bool }); ok && opaque.Opaque() {
		return false
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, a := img.At(x, y).RGBA()
			if a < 0xffff {
				return true
			}
		}
	}
	return false
}

func resizeToFit(src image.Image, maxDim int) image.Image {
	b := src.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= maxDim && srcH <= maxDim {
		return src
	}
	var dstW, dstH int
	if srcW >= srcH {
		dstW = maxDim
		dstH = max(1, int(int64(srcH)*int64(maxDim)/int64(srcW)))
	} else {
		dstH = maxDim
		dstW = max(1, int(int64(srcW)*int64(maxDim)/int64(srcH)))
	}
	return downscaleBox(src, dstW, dstH)
}

func downscaleBox(src image.Image, dstW, dstH int) *image.NRGBA {
	b := src.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	for dy := range dstH {
		sy0 := b.Min.Y + int(int64(dy)*int64(srcH)/int64(dstH))
		sy1 := b.Min.Y + int(int64(dy+1)*int64(srcH)/int64(dstH))
		if sy1 <= sy0 {
			sy1 = min(b.Max.Y, sy0+1)
		}
		for dx := range dstW {
			sx0 := b.Min.X + int(int64(dx)*int64(srcW)/int64(dstW))
			sx1 := b.Min.X + int(int64(dx+1)*int64(srcW)/int64(dstW))
			if sx1 <= sx0 {
				sx1 = min(b.Max.X, sx0+1)
			}
			var sumR, sumG, sumB, sumA, count uint64
			for sy := sy0; sy < sy1; sy++ {
				for sx := sx0; sx < sx1; sx++ {
					c := color.NRGBAModel.Convert(src.At(sx, sy)).(color.NRGBA)
					sumR += uint64(c.R) * uint64(c.A)
					sumG += uint64(c.G) * uint64(c.A)
					sumB += uint64(c.B) * uint64(c.A)
					sumA += uint64(c.A)
					count++
				}
			}
			if sumA > 0 {
				dst.SetNRGBA(dx, dy, color.NRGBA{
					R: uint8((sumR + sumA/2) / sumA),
					G: uint8((sumG + sumA/2) / sumA),
					B: uint8((sumB + sumA/2) / sumA),
					A: uint8((sumA + count/2) / count),
				})
			}
		}
	}
	return dst
}

func jpegEXIFOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	pos := 2
	for pos < len(data) {
		if data[pos] != 0xFF {
			return 1
		}
		for pos < len(data) && data[pos] == 0xFF {
			pos++
		}
		if pos >= len(data) {
			return 1
		}
		marker := data[pos]
		pos++
		if marker == 0xD9 || marker == 0xDA {
			return 1
		}
		if marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			continue
		}
		if pos+2 > len(data) {
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		if segLen < 2 || pos+segLen > len(data) {
			return 1
		}
		payload := data[pos+2 : pos+segLen]
		pos += segLen
		if marker == 0xE1 && len(payload) >= 14 && bytes.Equal(payload[:6], []byte("Exif\x00\x00")) {
			if orient := parseTIFFOrientation(payload[6:]); orient != 0 {
				return orient
			}
		}
	}
	return 1
}

func parseTIFFOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 0
	}
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0
	}
	if order.Uint16(tiff[2:4]) != 42 {
		return 0
	}
	ifd0 := int64(order.Uint32(tiff[4:8]))
	if ifd0 < 8 || ifd0+2 > int64(len(tiff)) {
		return 0
	}
	count := int64(order.Uint16(tiff[ifd0 : ifd0+2]))
	entriesStart := ifd0 + 2
	if entriesStart+count*12 > int64(len(tiff)) {
		return 0
	}
	for i := range count {
		off := entriesStart + i*12
		tag := order.Uint16(tiff[off : off+2])
		typ := order.Uint16(tiff[off+2 : off+4])
		cnt := order.Uint32(tiff[off+4 : off+8])
		if tag == 0x0112 && typ == 3 && cnt == 1 {
			val := int(order.Uint16(tiff[off+8 : off+10]))
			if val >= 1 && val <= 8 {
				return val
			}
			return 0
		}
	}
	return 0
}

func applyOrientation(src image.Image, orientation int) image.Image {
	if orientation < 2 || orientation > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dstW, dstH := w, h
	if orientation >= 5 {
		dstW, dstH = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	for y := range h {
		for x := range w {
			c := color.NRGBAModel.Convert(src.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			var dx, dy int
			switch orientation {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			dst.SetNRGBA(dx, dy, c)
		}
	}
	return dst
}

func isAnimatedWebP(data []byte) (bool, error) {
	if len(data) < 12 || !bytes.Equal(data[:4], []byte("RIFF")) || !bytes.Equal(data[8:12], []byte("WEBP")) {
		return false, errors.New("missing RIFF/WEBP header")
	}
	pos := 12
	for pos < len(data) {
		if pos+8 > len(data) {
			return false, errors.New("truncated WebP chunk header")
		}
		fourCC := string(data[pos : pos+4])
		size := int64(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		payloadStart := int64(pos) + 8
		payloadEnd := payloadStart + size
		if size < 0 || payloadEnd > int64(len(data)) {
			return false, errors.New("truncated WebP chunk payload")
		}
		switch fourCC {
		case "VP8X":
			if size < 10 {
				return false, errors.New("short VP8X chunk")
			}
			if data[payloadStart]&0x02 != 0 {
				return true, nil
			}
		case "ANIM", "ANMF":
			return true, nil
		}
		next := payloadEnd + (size & 1)
		if next > int64(len(data)) {
			next = int64(len(data))
		}
		pos = int(next)
	}
	return false, nil
}

func gifFrameCount(data []byte) (int, error) {
	if len(data) < 13 || (!bytes.Equal(data[:6], []byte("GIF87a")) && !bytes.Equal(data[:6], []byte("GIF89a"))) {
		return 0, errors.New("missing GIF header")
	}
	pos := 13
	if data[10]&0x80 != 0 {
		gctSize := 3 * (1 << ((data[10] & 0x07) + 1))
		if pos+gctSize > len(data) {
			return 0, errors.New("truncated global color table")
		}
		pos += gctSize
	}
	frames := 0
	for pos < len(data) {
		switch data[pos] {
		case 0x3B:
			return frames, nil
		case 0x21:
			if pos+2 > len(data) {
				return 0, errors.New("truncated extension block")
			}
			pos += 2
			next, err := skipGIFSubBlocks(data, pos)
			if err != nil {
				return 0, err
			}
			pos = next
		case 0x2C:
			frames++
			if frames > 1 {
				return frames, nil
			}
			if pos+10 > len(data) {
				return 0, errors.New("truncated image descriptor")
			}
			w := binary.LittleEndian.Uint16(data[pos+5 : pos+7])
			h := binary.LittleEndian.Uint16(data[pos+7 : pos+9])
			if w == 0 || h == 0 {
				return 0, errors.New("zero-sized GIF frame")
			}
			packed := data[pos+9]
			pos += 10
			if packed&0x80 != 0 {
				lctSize := 3 * (1 << ((packed & 0x07) + 1))
				if pos+lctSize > len(data) {
					return 0, errors.New("truncated local color table")
				}
				pos += lctSize
			}
			if pos >= len(data) {
				return 0, errors.New("missing LZW minimum code size")
			}
			pos++
			next, err := skipGIFSubBlocks(data, pos)
			if err != nil {
				return 0, err
			}
			pos = next
		default:
			return 0, fmt.Errorf("unexpected GIF block introducer 0x%02x", data[pos])
		}
	}
	return frames, nil
}

func skipGIFSubBlocks(data []byte, pos int) (int, error) {
	for {
		if pos >= len(data) {
			return 0, errors.New("truncated GIF sub-block")
		}
		n := int(data[pos])
		pos++
		if n == 0 {
			return pos, nil
		}
		if pos+n > len(data) {
			return 0, errors.New("truncated GIF sub-block payload")
		}
		pos += n
	}
}
