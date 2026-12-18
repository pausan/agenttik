package screen

import (
	"cmp"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"

	"github.com/pausan/agenttik/app/internal/screen/vpx"
)

// TestScreenMeasure reports what a viewer gets from a real 1080p X screen:
// frames per second, bitrate and time per frame, for a screen scrolling
// text-like rows and for one where only a few words change. The viewer
// acknowledges every frame at once, like a fast client on a LAN.
//
//	AGENTTIK_SCREEN_MEASURE=1 go test ./app/internal/screen -run TestScreenMeasure -v
func TestScreenMeasure(t *testing.T) {
	if os.Getenv("AGENTTIK_SCREEN_MEASURE") == "" {
		t.Skip("set AGENTTIK_SCREEN_MEASURE=1")
	}
	startXvfbSized(t, "1920x1080x24")
	for _, scene := range []string{"scrolling", "typing"} {
		for _, codec := range Codecs() {
			t.Run(scene+"/"+codec, func(t *testing.T) { measure(t, scene, codec) })
		}
	}
}

func startXvfbSized(t *testing.T, geometry string) {
	t.Helper()
	old := xvfbScreen
	xvfbScreen = geometry
	defer func() { xvfbScreen = old }()
	startXvfb(t)
}

// page draws on a full-screen 1080p window: rows of word-sized blocks like
// a page of text, scrolled 6 pixels further each frame, or one more word.
type page struct {
	conn      *xgb.Conn
	win       xproto.Window
	gc, white xproto.Gcontext
	red       xproto.Gcontext // words, which always change what is under them
}

func newPage(t *testing.T) *page {
	conn, err := xgb.NewConn()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	scr := xproto.Setup(conn).DefaultScreen(conn)
	p := &page{conn: conn, win: window(t, conn, 0, 0, 1920, 1080, 0xf0f0f0, 0)}
	p.gc, _ = xproto.NewGcontextId(conn)
	xproto.CreateGC(conn, p.gc, xproto.Drawable(p.win), xproto.GcForeground, []uint32{0x202020})
	p.white, _ = xproto.NewGcontextId(conn)
	xproto.CreateGC(conn, p.white, xproto.Drawable(p.win), xproto.GcForeground, []uint32{scr.WhitePixel})
	p.red, _ = xproto.NewGcontextId(conn)
	xproto.CreateGC(conn, p.red, xproto.Drawable(p.win), xproto.GcForeground, []uint32{0xd03030})
	return p
}

func (p *page) scroll(frame int) {
	var rects []xproto.Rectangle
	xproto.PolyFillRectangle(p.conn, xproto.Drawable(p.win), p.white, []xproto.Rectangle{{Width: 1920, Height: 1080}})
	for row := 0; row < 60; row++ {
		y := (row*22 - frame*6) % 1320
		if y < 0 {
			y += 1320
		}
		for x := 40; x < 1800; {
			w := 20 + (row*37+x*13)%90
			rects = append(rects, xproto.Rectangle{X: int16(x), Y: int16(y), Width: uint16(w), Height: 12})
			x += w + 10
		}
	}
	p.fill(rects)
}

func (p *page) word(frame int) {
	x := 40 + (frame*47)%1700
	y := 100 + (frame/36)%40*22
	xproto.PolyFillRectangle(p.conn, xproto.Drawable(p.win), p.red, []xproto.Rectangle{{X: int16(x), Y: int16(y), Width: 40, Height: 12}})
	xproto.GetInputFocus(p.conn).Reply() //nolint:errcheck // flush
}

func (p *page) fill(rects []xproto.Rectangle) {
	xproto.PolyFillRectangle(p.conn, xproto.Drawable(p.win), p.gc, rects)
	xproto.GetInputFocus(p.conn).Reply() //nolint:errcheck // flush
}

func measure(t *testing.T, scene, codec string) {
	p := newPage(t)
	draw := p.word
	if scene == "scrolling" {
		draw = p.scroll
	}

	m := NewManager(Open)
	defer m.Close()
	v, err := m.Watch(codec)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()

	stop := make(chan struct{})
	go func() {
		tick := time.NewTicker(time.Second / 30)
		defer tick.Stop()
		for frame := 0; ; frame++ {
			select {
			case <-stop:
				return
			case <-tick.C:
				draw(frame)
			}
		}
	}()
	defer close(stop)

	const settle, span = time.Second, 5 * time.Second
	var frames, bytes int
	var started time.Time
	deadline := time.After(settle + span)
	warm := time.After(settle)
	for {
		select {
		case msg := <-v.Messages():
			if msg.Type != "frame" {
				continue
			}
			v.Ack(msg.Seq)
			if started.IsZero() {
				continue
			}
			frames++
			bytes += len(msg.Data) * 3 / 4
			for _, b := range msg.Bands {
				bytes += len(b.Data) * 3 / 4
			}
		case <-warm:
			started = time.Now()
		case <-deadline:
			secs := time.Since(started).Seconds()
			t.Logf("%-9s %-4s %5.1f fps  %6.2f Mbps  %6.1f KB/frame",
				scene, codec, float64(frames)/secs, float64(bytes)*8/secs/1e6, float64(bytes)/1024/max(1, float64(frames)))
			return
		}
	}
}

// TestScreenLatency measures how long a change on the screen takes to reach
// a viewer over simulated links: while the page scrolls, and when a word
// appears some time after scrolling stopped, which is when a still screen is
// being refined. It also reports the largest frame, what refining costs and
// the still screen's quality. AGENTTIK_SCREEN_CODEC picks the codec
// (vp9-444 by default), AGENTTIK_SCREEN_QUALITY the preset (auto) and
// AGENTTIK_SCREEN_LINKS a pattern of links (1Mbps, 4Mbps, LAN).
//
//	AGENTTIK_SCREEN_MEASURE=1 go test ./app/internal/screen -run TestScreenLatency -v
func TestScreenLatency(t *testing.T) {
	if os.Getenv("AGENTTIK_SCREEN_MEASURE") == "" {
		t.Skip("set AGENTTIK_SCREEN_MEASURE=1")
	}
	if err := vpx.Load(); err != nil {
		t.Skip(err)
	}
	startXvfbSized(t, "1920x1080x24")
	measurePSNR = true
	defer func() { measurePSNR = false }()
	codec := os.Getenv("AGENTTIK_SCREEN_CODEC")
	if codec == "" {
		codec = "vp9-444"
	}
	links := regexp.MustCompile(cmp.Or(os.Getenv("AGENTTIK_SCREEN_LINKS"), "."))
	for _, l := range []struct {
		name   string
		rate   float64
		oneWay time.Duration
	}{
		{"1Mbps", 1e6, 50 * time.Millisecond},
		{"4Mbps", 4e6, 20 * time.Millisecond},
		{"LAN", 200e6, time.Millisecond},
	} {
		if links.MatchString(l.name) {
			t.Run(l.name, func(t *testing.T) { latency(t, codec, l.rate, l.oneWay) })
		}
	}
}

func latency(t *testing.T, codec string, rate float64, oneWay time.Duration) {
	p := newPage(t)
	m := NewManager(Open)
	defer m.Close()
	v, err := m.Watch(codec)
	if err != nil {
		t.Fatal(err)
	}
	preset := cmp.Or(os.Getenv("AGENTTIK_SCREEN_QUALITY"), "auto")
	v.SetQuality(preset)
	l := newSimLink(v, rate, oneWay)
	pumped := make(chan struct{})
	go func() {
		defer close(pumped)
		for msg := range v.Messages() {
			if msg.Type == "frame" {
				l.send(msg)
			}
		}
	}()

	type mark struct {
		at     time.Time
		word   bool
		offset time.Duration
	}
	var marks []mark
	frame := 0
	scrollFor := func(d time.Duration, record bool) {
		tick := time.NewTicker(time.Second / 30)
		defer tick.Stop()
		for end := time.Now().Add(d); time.Now().Before(end); <-tick.C {
			p.scroll(frame)
			frame++
			if record {
				marks = append(marks, mark{at: time.Now()})
			}
		}
	}
	scrollFor(3*time.Second, false) // the rate settles on the link
	time.Sleep(1500 * time.Millisecond)
	warm := time.Now()
	offsets := []time.Duration{100, 250, 350, 450, 600, 900}
	for rep := 0; rep < 2; rep++ {
		for i, off := range offsets {
			scrollFor(time.Second, true)
			stopped := time.Now()
			time.Sleep(off*time.Millisecond - time.Since(stopped))
			p.word(rep*len(offsets) + i)
			marks = append(marks, mark{at: time.Now(), word: true, offset: off})
			time.Sleep(1500 * time.Millisecond)
		}
	}
	v.mu.Lock()
	kbps := v.rate.kbps
	v.mu.Unlock()
	v.Close()
	<-pumped
	l.close()

	frames := l.frames()
	// shows is how long after `at` the first new picture arrived.
	shows := func(at time.Time) (time.Duration, bool) {
		for _, f := range frames {
			if !f.msg.refine && f.sent.After(at) {
				return f.arrived.Sub(at), true
			}
		}
		return 0, false
	}
	var scroll []time.Duration
	words := map[time.Duration][]time.Duration{}
	var stillPSNR []float64
	for _, mk := range marks {
		d, ok := shows(mk.at)
		if !ok {
			continue
		}
		if !mk.word {
			scroll = append(scroll, d)
			continue
		}
		words[mk.offset] = append(words[mk.offset], d)
		if mk.offset == 900 {
			for i := len(frames) - 1; i >= 0; i-- {
				if frames[i].sent.Before(mk.at) {
					stillPSNR = append(stillPSNR, frames[i].msg.psnr)
					break
				}
			}
		}
	}
	slices.Sort(scroll)
	pct := func(q float64) time.Duration {
		if len(scroll) == 0 {
			return 0
		}
		return scroll[int(q*float64(len(scroll)-1))].Round(time.Millisecond)
	}
	var biggest, refineBytes, refineBiggest, refines int
	for _, f := range frames {
		if f.sent.Before(warm) {
			continue
		}
		biggest = max(biggest, f.bytes)
		if f.msg.refine {
			refines++
			refineBytes += f.bytes
			refineBiggest = max(refineBiggest, f.bytes)
		}
	}
	var sb strings.Builder
	for _, off := range offsets {
		ds := words[off]
		worst := time.Duration(0)
		for _, d := range ds {
			worst = max(worst, d)
		}
		fmt.Fprintf(&sb, " +%d:%v", off, worst.Round(time.Millisecond))
	}
	psnr := 0.0
	for _, x := range stillPSNR {
		psnr += x / float64(len(stillPSNR))
	}
	t.Logf("%s %s: scroll p50 %v p95 %v | word after stop (worst)%s | largest frame %d KB | %d refines, %d KB, largest %d KB | still %.1f dB | cap %.0f kbps",
		codec, preset, pct(0.5), pct(0.95), sb.String(), biggest/1024, refines, refineBytes/1024, refineBiggest/1024, psnr, kbps)
}
