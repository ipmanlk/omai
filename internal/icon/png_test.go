package icon

import (
	"bytes"
	"image"
	"image/png"
	"testing"
)

func encodePNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var output bytes.Buffer
	imageRGBA := image.NewRGBA(image.Rect(0, 0, width, height))
	if err := png.Encode(&output, imageRGBA); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func TestValidPNG(t *testing.T) {
	valid := encodePNG(t, 1, 1)
	tooLarge := encodePNG(t, maxDimension+1, 1)
	notPNG := []byte("not a png")
	tests := []struct {
		name     string
		data     []byte
		maxBytes int
		want     bool
	}{
		{name: "valid within limit", data: valid, maxBytes: len(valid), want: true},
		{name: "over byte limit", data: valid, maxBytes: len(valid) - 1},
		{name: "empty", data: nil, maxBytes: len(valid)},
		{name: "malformed", data: notPNG, maxBytes: len(notPNG)},
		{name: "oversized dimension", data: tooLarge, maxBytes: len(tooLarge)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := ValidPNG(test.data, test.maxBytes); got != test.want {
				t.Errorf("ValidPNG() = %t, want %t", got, test.want)
			}
		})
	}
}
