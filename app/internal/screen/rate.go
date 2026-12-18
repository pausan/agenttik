package screen

import (
	"math"
	"time"
)

// rateControl fits one viewer's stream to its link, the way a video call
// does: by watching queueing delay rather than loss, which a TCP link never
// shows. The viewer reports when each frame arrived on its own clock; less
// the time it was sent, that is the one-way delay plus an unknown, constant
// clock offset. The smallest value over the last ten seconds is the empty
// link, so anything above it is frames waiting in a queue somewhere.
//
// Queueing cuts the bitrate cap to what the viewer is actually receiving;
// a calm link raises it again. The frame rate follows the cap, so a slow link
// gets fewer, sharp frames rather than many blurred ones. See
// specs/096-screen.md.
type rateControl struct {
	kbps    float64 // the encoder's cap
	recvKbs float64 // what the viewer says it receives
	queue   time.Duration
	delays  []delaySample
	rtts    []delaySample // round trips, frame sent to acknowledged
	minRTT  time.Duration // the shortest of them: the link without a queue

	calmSince, lastCut, lastGrow time.Time
	queueAtCut                   time.Duration
}

type delaySample struct {
	at    time.Time
	delay time.Duration
}

const (
	maxKbps   = 8000
	minKbps   = 100
	startKbps = 2000

	baseWindow   = 10 * time.Second // how long the empty-link delay is remembered
	congested    = 50 * time.Millisecond
	calm         = 25 * time.Millisecond
	calmFor      = 500 * time.Millisecond
	growEvery    = 200 * time.Millisecond
	growBy       = 1.06
	cutBy        = 0.85
	cutEvery     = 300 * time.Millisecond
	usedShare    = 0.5 // of the cap a stream must use for it to grow
	kbitPerFrame = 30  // the least a frame gets before the rate drops
	minFPS       = 5
	// What may be unacknowledged beyond the empty link's round trip.
	windowSlack = 40 * time.Millisecond
	minWindow   = 2        // frames
	minBytes    = 16 << 10 // so one larger frame can always go
)

func newRateControl(now time.Time) *rateControl {
	return &rateControl{kbps: startKbps, calmSince: now}
}

// received records that a frame of `bytes` sent at `sent` arrived at
// `arrived` on the viewer's clock, and what the viewer has been receiving.
// The frame's own time on the link is not queueing: on a slow link a large
// frame alone takes tens of milliseconds.
func (r *rateControl) received(sent time.Time, arrived time.Duration, bytes int, recvKbps float64, now time.Time) {
	if recvKbps > 0 {
		r.recvKbs = recvKbps
	}
	delay := arrived - time.Duration(sent.UnixNano())
	var base time.Duration
	r.delays, base = remember(r.delays, delay, now)
	// Counted at the cap, a frame's own time is too long while the cap is
	// below the link, which only hides queueing that is not there.
	own := time.Duration(float64(bytes*8) / r.kbps * float64(time.Millisecond))
	r.queue = max(0, delay-base-own)
	r.adjust(now)
}

// rtt records a round trip, from a frame's sending to its acknowledgement.
func (r *rateControl) rtt(d time.Duration, now time.Time) {
	r.rtts, r.minRTT = remember(r.rtts, d, now)
}

// remember adds d to the samples of the last baseWindow and answers the
// smallest of them.
func remember(samples []delaySample, d time.Duration, now time.Time) ([]delaySample, time.Duration) {
	cut := 0
	for cut < len(samples) && now.Sub(samples[cut].at) > baseWindow {
		cut++
	}
	copy(samples, samples[cut:])
	samples = append(samples[:len(samples)-cut], delaySample{at: now, delay: d})
	least := d
	for _, s := range samples {
		least = min(least, s.delay)
	}
	return samples, least
}

func (r *rateControl) adjust(now time.Time) {
	switch {
	case r.queue > congested:
		r.calmSince = now
		// A cut takes a queue's length to show. Until then, and while the
		// queue is draining, there is nothing new to react to.
		if now.Sub(r.lastCut) < cutEvery+r.queueAtCut || r.queue < r.queueAtCut {
			return
		}
		next := r.kbps * cutBy
		if r.recvKbs > 0 {
			next = min(next, r.recvKbs*0.9)
		}
		r.kbps = max(minKbps, next)
		r.lastCut, r.queueAtCut = now, r.queue
	case r.queue > calm:
		r.calmSince = now
	case r.queueAtCut > 0:
		r.queueAtCut = 0 // drained
	case now.Sub(r.calmSince) >= calmFor && now.Sub(r.lastGrow) >= growEvery && r.recvKbs >= r.kbps*usedShare:
		// Only a stream that uses its cap learns the link can take more: a
		// still screen's small frames pass a full link's test too.
		r.kbps = min(maxKbps, r.kbps*growBy)
		r.lastGrow = now
	}
}

// fps is how many frames a second the cap allows, each with a useful
// budget.
func (r *rateControl) fps() int {
	return int(math.Max(minFPS, math.Min(frameRate, r.kbps/kbitPerFrame)))
}

func (r *rateControl) interval() time.Duration { return time.Second / time.Duration(r.fps()) }

// window is how much may be unacknowledged: the empty link's round trip of
// frames and of bytes at the cap, plus a little slack, so a long link is not
// starved and a slow one does not queue. The shortest round trip rather than
// a smoothed one: a queue lengthens round trips, and must not widen the
// window that lets it grow.
func (r *rateControl) window() (frames, bytes int) {
	span := r.minRTT + windowSlack
	frames = int(math.Ceil(float64(r.fps()) * span.Seconds()))
	bytes = int(r.kbps * 1000 / 8 * span.Seconds())
	return max(minWindow, min(frames, 30)), max(minBytes, bytes)
}
