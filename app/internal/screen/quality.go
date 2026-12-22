package screen

// A quality preset is what a viewer trades between sharpness and speed: the
// largest size a screen is encoded at, the constant quality level of frames
// in motion, and how sharp a still screen is refined. The link still sets
// the bitrate cap and the frame rate. See specs/096-screen.md.
type quality struct {
	maxW, maxH int // larger screens are divided down to fit
	crf        int // VP8/VP9 constant quality level; 0 takes the codec's
	floor      int // the sharpest quantizer a still screen is refined to; 0 follows the cap
	jpeg       int // the best JPEG quality
}

var qualities = map[string]quality{
	"auto": {maxW: 2560, maxH: 1600, jpeg: jpegQuality},
	"low":  {maxW: 1280, maxH: 800, crf: 40, floor: 16, jpeg: 45},
	"mid":  {maxW: 2560, maxH: 1600, crf: 34, floor: 10, jpeg: 60},
	"high": {maxW: 2560, maxH: 1600, crf: 24, floor: 4, jpeg: 85},
}

// scale is what each side of a w x h screen is divided by to fit, 1 to 4.
func (q quality) scale(w, h int) int {
	s := max((w+q.maxW-1)/q.maxW, (h+q.maxH-1)/q.maxH)
	return min(max(s, 1), 4)
}

// refineFloor is the sharpest quantizer a still screen is refined to at a
// cap of kbps.
func (q quality) refineFloor(kbps int) int {
	if q.floor > 0 {
		return q.floor
	}
	return refineQ(kbps)
}
