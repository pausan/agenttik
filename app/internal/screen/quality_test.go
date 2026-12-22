package screen

import "testing"

func TestQualityScale(t *testing.T) {
	for _, c := range []struct {
		preset string
		w, h   int
		want   int
	}{
		{"auto", 1920, 1080, 1},
		{"auto", 2560, 1600, 1},
		{"auto", 3840, 2160, 2},
		{"auto", 2880, 1800, 2},
		{"low", 1920, 1080, 2},
		{"low", 1280, 800, 1},
		{"low", 3840, 2160, 3},
		{"low", 7680, 4320, 4}, // no further than 4
		{"mid", 2560, 1440, 1},
		{"high", 3840, 2160, 2},
	} {
		if got := qualities[c.preset].scale(c.w, c.h); got != c.want {
			t.Errorf("%s at %dx%d: scale %d, want %d", c.preset, c.w, c.h, got, c.want)
		}
	}
}

func TestQualityRefineFloor(t *testing.T) {
	if got := qualities["auto"].refineFloor(5000); got != refineQ(5000) {
		t.Errorf("auto follows the cap: %d", got)
	}
	if got := qualities["low"].refineFloor(8000); got != 16 {
		t.Errorf("low at 8 Mbit/s: %d", got)
	}
}
