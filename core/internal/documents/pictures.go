package documents

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"strings"

	"github.com/gen2brain/h265/heic"
	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

func pictureFormat(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "png"
	case bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}):
		return "jpeg"
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		return "gif"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "webp"
	case bytes.HasPrefix(data, []byte("II*\x00")), bytes.HasPrefix(data, []byte("MM\x00*")):
		return "tiff"
	case isBMP(data):
		return "bmp"
	case len(data) >= 12 && string(data[4:8]) == "ftyp" && strings.Contains(" heic heix hevc hevx heim heis hevm hevs mif1 msf1 ", " "+string(data[8:12])+" "):
		return "heic"
	case len(data) >= 12 && string(data[4:8]) == "ftyp" && strings.Contains(" avif avis ", " "+string(data[8:12])+" "):
		return "avif"
	}
	return ""
}

func isBMP(data []byte) bool {
	if len(data) < 26 || string(data[:2]) != "BM" || binary.LittleEndian.Uint32(data[6:10]) != 0 {
		return false
	}
	switch binary.LittleEndian.Uint32(data[14:18]) {
	case 12, 40, 52, 56, 108, 124:
		return true
	}
	return false
}

func readPicture(data []byte, format string) (Result, error) {
	label := strings.ToUpper(format)
	orientation := 1
	if format == "jpeg" {
		orientation = jpegOrientation(data)
	}
	if (format == "png" || format == "jpeg") && orientation == 1 && len(data) <= maxPictureBytes {
		if config, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil && max(config.Width, config.Height) <= PictureEdge {
			return Result{Kind: "picture", Text: fmt.Sprintf("Picture: %s %d×%d, attached.", label, config.Width, config.Height),
				Pictures: []Picture{{Name: "picture." + extension(format), MediaType: "image/" + format, Data: data}}}, nil
		}
	}
	var picture image.Image
	var err error
	if format == "heic" {
		picture, err = heic.Decode(bytes.NewReader(data), heic.Options{AutoRotate: true})
	} else {
		picture, _, err = image.Decode(bytes.NewReader(data))
	}
	if err != nil {
		return Result{}, fmt.Errorf("%w: the %s picture cannot be decoded", ErrDocument, label)
	}
	width, height := picture.Bounds().Dx(), picture.Bounds().Dy()
	if orientation >= 5 {
		width, height = height, width
	}
	picture = upright(fit(picture), orientation)
	target := "png"
	if format == "jpeg" || format == "heic" {
		target = "jpeg"
	}
	converted, err := encode(picture, target)
	if err == nil && target == "png" && len(converted) > maxPictureBytes {
		target = "jpeg"
		converted, err = encode(picture, target)
	}
	if err != nil {
		return Result{}, err
	}
	if len(converted) > maxPictureBytes {
		return Result{}, fmt.Errorf("%w: the picture stays over 6 MiB after conversion", ErrDocument)
	}
	return Result{Kind: "picture",
		Text: fmt.Sprintf("Picture: %s %d×%d, attached as %s %d×%d.", label, width, height, strings.ToUpper(target),
			picture.Bounds().Dx(), picture.Bounds().Dy()),
		Pictures: []Picture{{Name: "picture." + extension(target), MediaType: "image/" + target, Data: converted}}}, nil
}

func fit(picture image.Image) *image.RGBA {
	bounds := picture.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if longer := max(width, height); longer > PictureEdge {
		if width >= height {
			width, height = PictureEdge, max(1, (height*PictureEdge+longer/2)/longer)
		} else {
			width, height = max(1, (width*PictureEdge+longer/2)/longer), PictureEdge
		}
	}
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	if width == bounds.Dx() && height == bounds.Dy() {
		draw.Draw(canvas, canvas.Bounds(), picture, bounds.Min, draw.Src)
	} else {
		catmullRom(canvas, picture)
	}
	return canvas
}

func upright(picture *image.RGBA, orientation int) *image.RGBA {
	if orientation < 2 || orientation > 8 {
		return picture
	}
	w, h := picture.Rect.Dx(), picture.Rect.Dy()
	width, height := w, h
	if orientation >= 5 {
		width, height = h, w
	}
	turned := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			var sx, sy int
			switch orientation {
			case 2:
				sx, sy = w-1-x, y
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sx, sy = x, h-1-y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			}
			copy(turned.Pix[turned.PixOffset(x, y):][:4], picture.Pix[picture.PixOffset(sx, sy):][:4])
		}
	}
	return turned
}

func jpegOrientation(data []byte) int {
	for i := 2; i+4 <= len(data) && data[i] == 0xff; {
		marker, size := data[i+1], int(binary.BigEndian.Uint16(data[i+2:]))
		if marker == 0xda || size < 2 || i+2+size > len(data) {
			break
		}
		if segment := data[i+4 : i+2+size]; marker == 0xe1 && bytes.HasPrefix(segment, []byte("Exif\x00\x00")) {
			return exifOrientation(segment[6:])
		}
		i += 2 + size
	}
	return 1
}

func exifOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	ifd := int(order.Uint32(tiff[4:]))
	if ifd < 8 || ifd+2 > len(tiff) {
		return 1
	}
	entries := int(order.Uint16(tiff[ifd:]))
	for i := range entries {
		entry := ifd + 2 + 12*i
		if entry+12 > len(tiff) {
			break
		}
		if order.Uint16(tiff[entry:]) == 0x0112 && order.Uint16(tiff[entry+2:]) == 3 {
			if value := int(order.Uint16(tiff[entry+8:])); value >= 1 && value <= 8 {
				return value
			}
		}
	}
	return 1
}

func encode(picture image.Image, format string) ([]byte, error) {
	var out bytes.Buffer
	var err error
	if format == "jpeg" {
		if opaque, ok := picture.(interface{ Opaque() bool }); ok && !opaque.Opaque() {
			picture = onWhite(picture)
		}
		err = jpeg.Encode(&out, picture, &jpeg.Options{Quality: 85})
	} else {
		err = png.Encode(&out, picture)
	}
	return out.Bytes(), err
}

func onWhite(picture image.Image) *image.RGBA {
	bounds := picture.Bounds()
	canvas := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(canvas, canvas.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(canvas, canvas.Bounds(), picture, bounds.Min, draw.Over)
	return canvas
}

func extension(format string) string {
	if format == "jpeg" {
		return "jpg"
	}
	return format
}
