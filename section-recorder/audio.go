package main

import "sync"

// Sound for a recording: 16-bit stereo PCM arriving from MultiGridView, kept
// in step with the video's own timeline.

const audioRate = 48000 // what recordings store (AAC and AVI)

// audioFeed buffers incoming sound (interleaved stereo int16 at audioRate).
type audioFeed struct {
	mu      sync.Mutex
	buf     []int16
	inRate  int
	resamp  resampler
	gotData bool
	peak    int16 // loudest sample since the last check, for "no sound" warnings
}

func newAudioFeed(inRate int) *audioFeed {
	if inRate <= 0 {
		inRate = audioRate
	}
	return &audioFeed{inRate: inRate, resamp: resampler{from: inRate, to: audioRate}}
}

// Push adds samples as they arrive. At most 5 seconds are kept.
func (a *audioFeed) Push(pcm []int16) {
	if len(pcm) < 2 {
		return
	}
	pcm = pcm[:len(pcm)&^1]
	if a.inRate != audioRate {
		pcm = a.resamp.Process(pcm)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.gotData = true
	for _, v := range pcm {
		if v > a.peak {
			a.peak = v
		} else if -v > a.peak {
			a.peak = -v
		}
	}
	a.buf = append(a.buf, pcm...)
	if limit := audioRate * 2 * 5; len(a.buf) > limit {
		a.buf = append(a.buf[:0], a.buf[len(a.buf)-limit:]...)
	}
}

// Discard drops whatever is buffered (while paused, or at the start).
func (a *audioFeed) Discard() {
	a.mu.Lock()
	a.buf = a.buf[:0]
	a.mu.Unlock()
}

// TakePeak returns the loudest sample since the last call and resets it.
func (a *audioFeed) TakePeak() (int16, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, got := a.peak, a.gotData
	a.peak = 0
	return p, got
}

// take removes up to n stereo frames from the buffer.
func (a *audioFeed) take(n int) []int16 {
	a.mu.Lock()
	defer a.mu.Unlock()
	k := min(n*2, len(a.buf))
	out := append([]int16(nil), a.buf[:k]...)
	a.buf = append(a.buf[:0], a.buf[k:]...)
	return out
}

func (a *audioFeed) buffered() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.buf) / 2
}

// audioClock decides how much sound goes into the file next, so that the
// sound track always matches the length of the video written so far.
type audioClock struct {
	written int64 // stereo frames written to the current file
}

const (
	audioMaxLag  = audioRate * 3 / 10 // fill with silence when sound is this far behind (0.3 s)
	audioKeepLag = audioRate / 10     // ... down to this much behind
	audioMaxLead = audioRate          // drop sound that is more than 1 s ahead
)

// next returns the samples to write for a video timeline of videoFrames at fps.
func (c *audioClock) next(feed *audioFeed, videoFrames int64, fps int) []int16 {
	target := videoFrames * audioRate / int64(fps)
	need := int(target - c.written)
	if need <= 0 {
		return nil
	}
	if extra := feed.buffered() - need; extra > audioMaxLead {
		feed.take(extra - audioRate/5) // sound arrived far ahead: catch up
	}
	out := feed.take(need)
	got := len(out) / 2
	if short := need - got; short > audioMaxLag {
		out = append(out, make([]int16, (short-audioKeepLag)*2)...) // a gap: silence
	}
	c.written += int64(len(out) / 2)
	return out
}

// resampler converts interleaved stereo int16 between rates (linear).
type resampler struct {
	from, to int
	pos      float64 // position in input frames, relative to the start of the current input
	last     [2]int16
	havePrev bool
}

func (r *resampler) Process(in []int16) []int16 {
	n := len(in) / 2
	if n == 0 || r.from <= 0 || r.to <= 0 {
		return nil
	}
	step := float64(r.from) / float64(r.to)
	// sample k of the extended input: k = -1 is the last frame of the previous call
	at := func(k, ch int) float64 {
		if k < 0 {
			if r.havePrev {
				return float64(r.last[ch])
			}
			return float64(in[ch])
		}
		return float64(in[k*2+ch])
	}
	var out []int16
	for r.pos < float64(n-1) {
		k := int(r.pos)
		if r.pos < 0 {
			k = -1
		}
		f := r.pos - float64(k)
		for ch := 0; ch < 2; ch++ {
			v := at(k, ch)*(1-f) + at(k+1, ch)*f
			out = append(out, int16(v))
		}
		r.pos += step
	}
	r.pos -= float64(n)
	r.last = [2]int16{in[(n-1)*2], in[(n-1)*2+1]}
	r.havePrev = true
	return out
}
