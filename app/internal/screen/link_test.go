package screen

import (
	"sync"
	"time"
)

// simLink carries a viewer's frames over a simulated connection, the way a
// slow link with a queue behaves: one frame at a time at rate bit/s, each
// starting oneWay after it was sent at the earliest. Every arrival is
// reported to the viewer with what it received over the last second, and
// acknowledged oneWay later, as a browser does.
type simLink struct {
	v      *Viewer
	rate   float64
	oneWay time.Duration
	queue  chan linkFrame
	done   chan struct{}
	acks   sync.WaitGroup

	mu        sync.Mutex
	delivered []linkFrame
	worst     time.Duration // the longest a frame waited behind others
}

type linkFrame struct {
	msg           Message
	bytes         int
	sent, arrived time.Time
}

func newSimLink(v *Viewer, rate float64, oneWay time.Duration) *simLink {
	l := &simLink{v: v, rate: rate, oneWay: oneWay, queue: make(chan linkFrame, 64), done: make(chan struct{})}
	go l.run()
	return l
}

// send puts a frame on the link now.
func (l *simLink) send(msg Message) {
	n := len(msg.Data) * 3 / 4
	for _, b := range msg.Bands {
		n += len(b.Data) * 3 / 4
	}
	l.queue <- linkFrame{msg: msg, bytes: n, sent: time.Now()}
}

func (l *simLink) close() {
	close(l.queue)
	<-l.done
	l.acks.Wait()
}

// frames is what has arrived so far.
func (l *simLink) frames() []linkFrame {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]linkFrame(nil), l.delivered...)
}

func (l *simLink) run() {
	defer close(l.done)
	free := time.Now()
	for f := range l.queue {
		start := f.sent.Add(l.oneWay)
		if free.After(start) {
			start = free
		}
		done := start.Add(time.Duration(float64(f.bytes*8) / l.rate * float64(time.Second)))
		free = done
		time.Sleep(time.Until(done))
		f.arrived = done
		l.mu.Lock()
		l.worst = max(l.worst, done.Sub(f.sent)-l.oneWay)
		l.delivered = append(l.delivered, f)
		var recent int
		var first time.Time
		for _, x := range l.delivered {
			if done.Sub(x.arrived) <= time.Second {
				if first.IsZero() {
					first = x.arrived
					continue
				}
				recent += x.bytes
			}
		}
		l.mu.Unlock()
		recv := 0.0
		if done.After(first) {
			recv = float64(recent*8) / done.Sub(first).Seconds() / 1000
		}
		l.v.Received(f.msg.Seq, float64(done.UnixNano())/1e6, recv)
		seq := f.msg.Seq
		l.acks.Add(1)
		time.AfterFunc(l.oneWay, func() { defer l.acks.Done(); l.v.Ack(seq) })
	}
}
