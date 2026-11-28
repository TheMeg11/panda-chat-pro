package main

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Avatars are tiny by design: the browser already crops to a square and
// encodes a ~256px WebP (usually 6–15 KB). The server enforces the same
// contract for any client: anything that is not already a small square is
// decoded, center-cropped, resized to 256×256 and re-encoded as JPEG q78.
const (
	avatarSide     = 256
	avatarKeepMax  = 64 << 10 // client output within budget is stored as-is
	avatarMaxPixel = 40_000_000
	// avatarMinSide: there is deliberately no 512 px floor — the browser
	// downsizes every pick to 256 px, so the only floor is "not a dot".
	avatarMinSide = 32
)

var errAvatarDecode = errors.New("avatar decode")
var errAvatarTooSmall = errors.New("avatar too small")

func normalizeAvatar(data []byte) ([]byte, error) {
	cfgImg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, errAvatarDecode
	}
	if cfgImg.Width <= 0 || cfgImg.Height <= 0 || cfgImg.Width*cfgImg.Height > avatarMaxPixel {
		return nil, errAvatarDecode
	}
	if cfgImg.Width < avatarMinSide || cfgImg.Height < avatarMinSide {
		return nil, errAvatarTooSmall
	}
	if cfgImg.Width == cfgImg.Height && cfgImg.Width <= avatarSide && len(data) <= avatarKeepMax {
		return data, nil
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errAvatarDecode
	}
	b := src.Bounds()
	side := b.Dx()
	if b.Dy() < side {
		side = b.Dy()
	}
	crop := image.Rect(b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2, 0, 0)
	crop.Max = image.Pt(crop.Min.X+side, crop.Min.Y+side)
	out := side
	if out > avatarSide {
		out = avatarSide
	}
	dst := image.NewRGBA(image.Rect(0, 0, out, out))
	// flatten transparency onto white (JPEG has no alpha)
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, crop, draw.Over, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 78}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
