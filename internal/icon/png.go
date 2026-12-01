// Package icon holds the bounded PNG validation shared by metadata extraction
// and desktop integration.
package icon

import (
	"bytes"
	"image/png"
)

const maxDimension = 4096

// ValidPNG reports whether data is a bounded, decodable PNG with sane
// dimensions. maxBytes is supplied by the caller because metadata extraction
// and generated icon files allow different sizes.
func ValidPNG(data []byte, maxBytes int) bool {
	if len(data) == 0 || len(data) > maxBytes {
		return false
	}
	config, err := png.DecodeConfig(bytes.NewReader(data))
	return err == nil &&
		config.Width > 0 && config.Height > 0 &&
		config.Width <= maxDimension && config.Height <= maxDimension
}
