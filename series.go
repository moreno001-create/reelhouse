package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"math"
	"math/bits"
	"math/cmplx"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// ---- series: episodes are recognized by their name, like "The Show S01E04 Rose"

// Episode is a video's place in a series.
type Episode struct {
	Series string `json:"series"`        // "" when someone said it isn't in one
	Key    string `json:"key,omitempty"` // the same for every way of writing the name
	Season int    `json:"season"`
	Number int    `json:"number"`
	Name   string `json:"name,omitempty"` // its own title
}

var (
	seasonRe = regexp.MustCompile(`(?i)^(.*?)[\s.\-(\[]*\bS(\d{1,2})[\s.\-]*E(\d{1,3})(?:\D|$)`)
	timesRe  = regexp.MustCompile(`(?i)^(.*?)[\s.\-(\[]+(\d{1,2})x(\d{2,3})(?:\D|$)`)
	// What's after an episode's name in the names of files.
	fileTalkRe = regexp.MustCompile(`(?i)[\s.\-(\[]*\b(?:\d{3,4}[pi]|4k|uhd|web(?:-?dl|-?rip)?|blu-?ray|b[dr]rip|dvd(?:rip)?|hdtv|hdr10?|x26[45]|h\.?26[45]|hevc|aac|ddp?\d|remux|proper|repack|amzn|nf|dsnp)\b.*$`)
)

func readName(name string) *Episode {
	name = strings.ReplaceAll(name, "_", " ")
	m := seasonRe.FindStringSubmatchIndex(name)
	if m == nil {
		m = timesRe.FindStringSubmatchIndex(name)
	}
	if m == nil {
		return nil
	}
	plain := func(s string) string {
		if !strings.Contains(strings.TrimSpace(s), " ") {
			s = strings.ReplaceAll(s, ".", " ")
		}
		s = strings.Trim(strings.Join(strings.Fields(s), " "), " -.([")
		for _, b := range []string{"()", "[]"} { // the end of a bracket that began before
			if strings.Count(s, b[1:]) > strings.Count(s, b[:1]) {
				s = strings.Trim(s, " -."+b[1:])
			}
		}
		return s
	}
	e := &Episode{Series: plain(name[m[2]:m[3]]), Season: int(number(name[m[4]:m[5]])), Number: int(number(name[m[6]:m[7]])), Name: plain(fileTalkRe.ReplaceAllString(name[m[7]:], ""))}
	if e.Key = seriesKey(e.Series); e.Key == "" {
		return nil
	}
	return e
}

func seriesKey(name string) string {
	return strings.Map(func(c rune) rune {
		if unicode.IsLetter(c) || unicode.IsDigit(c) {
			return unicode.ToLower(c)
		}
		return -1
	}, name)
}

// episode says where a video is in a series: as someone said, or by its title, or else by its file's name.
func (v *Video) episode() *Episode {
	if v.Show != nil {
		if v.Show.Series == "" {
			return nil
		}
		e := *v.Show
		e.Key = seriesKey(e.Series)
		if x := readName(v.Title); x != nil {
			e.Name = x.Name
		} else {
			e.Name = v.Title
		}
		return &e
	}
	if e := readName(v.Title); e != nil {
		return e
	}
	if e := readName(strings.TrimSuffix(v.File, filepath.Ext(v.File))); e != nil {
		e.Name = v.Title
		return e
	}
	return nil
}

func (e *Episode) check() error {
	e.Series = strings.Join(strings.Fields(clip(e.Series, 200)), " ")
	if e.Series != "" && (seriesKey(e.Series) == "" || e.Season < 0 || e.Season > 999 || e.Number < 0 || e.Number > 9999) {
		return errors.New("give the series a name, and the season and episode a number")
	}
	e.Key, e.Name = "", ""
	return nil
}

// ---- the opening that episodes share, to skip it

// Intro is where an episode's opening is, in seconds.
type Intro struct {
	From float64 `json:"from"`
	To   float64 `json:"to"`            // 0 when someone said there's none
	Own  bool    `json:"own,omitempty"` // someone said so: never changed by itself
}

// Openings are found by their sound: the first minutes of each episode become a row of numbers, one for every
// moment, that stay nearly the same when the same sound comes from another file (after Haitsma and Kalker). The longest
// stretch two episodes have in common is the opening.
const (
	soundRate = 5512
	soundHop  = 512
	soundSize = 2048
	soundMax  = 900 // seconds from the start that are listened to
	introMin  = 15
	introMax  = 180
)

const hopTime = float64(soundHop) / soundRate

// soundPrint gives a number for each moment; 0 stands for silence.
func soundPrint(samples []int16) []uint32 {
	const bands = 33
	var edge [bands + 1]int
	for i := range edge {
		edge[i] = int(math.Round(300 * math.Pow(2000.0/300, float64(i)/bands) * soundSize / soundRate))
	}
	window := make([]float64, soundSize)
	for i := range window {
		window[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/soundSize)
	}
	var out []uint32
	var before [bands]float64
	buf := make([]complex128, soundSize)
	for at := 0; at+soundSize <= len(samples); at += soundHop {
		loud := 0.0
		for i := range buf {
			x := float64(samples[at+i])
			loud += x * x
			buf[i] = complex(x*window[i], 0)
		}
		fft(buf)
		var now [bands]float64
		for b := range now {
			for k := edge[b]; k < max(edge[b+1], edge[b]+1); k++ {
				now[b] += real(buf[k])*real(buf[k]) + imag(buf[k])*imag(buf[k])
			}
		}
		var n uint32
		if math.Sqrt(loud/soundSize) > 60 {
			for b := range bands - 1 {
				if now[b]-now[b+1]-(before[b]-before[b+1]) > 0 {
					n |= 1 << b
				}
			}
			if n == 0 {
				n = 1
			}
		}
		before = now
		out = append(out, n)
	}
	return out
}

func fft(a []complex128) {
	n := len(a)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		if j ^= bit; i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		step := cmplx.Rect(1, -2*math.Pi/float64(size))
		for i := 0; i < n; i += size {
			w := complex(1, 0)
			for k := range size / 2 {
				x, y := a[i+k], a[i+k+size/2]*w
				a[i+k], a[i+k+size/2] = x+y, x-y
				w *= step
			}
		}
	}
}

// sharedSound finds the longest stretch a and b have in common: where it begins in each, and how long it is.
func sharedSound(a, b []uint32) (fromA, fromB, length float64) {
	const window = 32 // about three seconds: single moments differ, a stretch doesn't
	const most = window * 32 * 32 / 100
	bestA, bestB, bestN := 0, 0, 0
	wrong := make([]int, 0, max(len(a), len(b)))
	for shift := -len(b) + window; shift <= len(a)-window; shift++ {
		i0, j0 := max(0, shift), max(0, -shift)
		n := min(len(a)-i0, len(b)-j0)
		if n <= bestN {
			continue
		}
		wrong = wrong[:0]
		sum, begin := 0, -1
		for k := range n {
			x, y := a[i0+k], b[j0+k]
			w := bits.OnesCount32(x ^ y)
			if x == 0 || y == 0 {
				w = 16 // silence is no proof
			}
			wrong = append(wrong, w)
			sum += w
			if k >= window {
				sum -= wrong[k-window]
			}
			if k < window-1 {
				continue
			}
			if sum <= most {
				if begin < 0 {
					begin = k - window + 1
				}
				if m := k + 1 - begin; m > bestN {
					bestA, bestB, bestN = i0+begin, j0+begin, m
				}
			} else {
				begin = -1
			}
		}
	}
	// A window that's mostly right reaches past the ends: cut off what differs there.
	differs := func(k int) bool {
		n := 0
		for i := k; i < k+4; i++ {
			n += bits.OnesCount32(a[bestA+i] ^ b[bestB+i])
		}
		return n > 4*11
	}
	for bestN > 8 && differs(0) {
		bestA, bestB, bestN = bestA+1, bestB+1, bestN-1
	}
	for bestN > 8 && differs(bestN-4) {
		bestN--
	}
	if bestN <= 8 {
		return 0, 0, 0
	}
	return float64(bestA) * hopTime, float64(bestB) * hopTime, float64(bestN) * hopTime
}

func (l *Library) sameSeason(v *Video) []*Video {
	e := v.episode()
	if e == nil {
		return nil
	}
	var out []*Video
	for _, x := range l.videos {
		if x == v || x.Status != Ready || x.Result == nil || x.Result.Audio == "" || x.Deleted != nil {
			continue
		}
		if o := x.episode(); o != nil && o.Key == e.Key && o.Season == e.Season && o.Number != e.Number {
			out = append(out, x)
		}
	}
	slices.SortFunc(out, func(a, b *Video) int {
		d := func(x *Video) int { n := x.episode().Number - e.Number; return max(n, -n) }
		return d(a) - d(b)
	})
	return out
}

// needsSound says whether an episode's opening has yet to be looked for (called with the lock held).
func (l *Library) needsSound(v *Video) bool {
	return v.Heard != v.Made+" "+v.Print && v.Result.Audio != "" && len(l.sameSeason(v)) > 0
}

// findIntro listens to an episode, and compares it with the others of its season that were listened to.
func (l *Library) findIntro(ctx context.Context, x *extraJob, v Video) {
	args := append([]string{"-hide_banner", "-nostdin", "-v", "error"}, inputArgs(l.path(v.ID, "video.mp4"))...)
	cmd := exec.CommandContext(ctx, "ffmpeg", append(args, "-map", "0:a:0", "-t", strconv.Itoa(soundMax), "-ac", "1", "-ar", strconv.Itoa(soundRate), "-f", "s16le", "pipe:1")...)
	raw, err := cmd.Output()
	if ctx.Err() != nil {
		return
	}
	var mine []uint32
	if err == nil {
		samples := make([]int16, len(raw)/2)
		_, _ = binary.Decode(raw, binary.LittleEndian, samples)
		mine = soundPrint(samples)
		var b bytes.Buffer
		_ = binary.Write(&b, binary.LittleEndian, mine)
		err = os.WriteFile(l.path(v.ID, "sound.fp"), b.Bytes(), 0o640)
	}
	if err != nil {
		log.Printf("%s (%s): no opening looked for: %v", v.name(), v.ID, err)
	}
	type near struct{ id string }
	var others []near
	l.mu.Lock()
	if now := l.videos[v.ID]; now != nil {
		for _, o := range l.sameSeason(now) {
			if o.Heard == o.Made+" "+o.Print && len(others) < 3 {
				others = append(others, near{o.ID})
			}
		}
	}
	l.mu.Unlock()
	var found *Intro
	theirs := map[string]*Intro{}
	for _, o := range others {
		b, err := os.ReadFile(l.path(o.id, "sound.fp"))
		if err != nil || len(mine) == 0 {
			continue
		}
		print := make([]uint32, len(b)/4)
		_, _ = binary.Decode(b, binary.LittleEndian, print)
		a, c, n := sharedSound(mine, print)
		if n < introMin || n > introMax || n > v.Result.Duration/2 {
			continue // nothing, or the same episode twice
		}
		if found == nil || n > found.To-found.From {
			found = &Intro{From: math.Round(a*10) / 10, To: math.Round((a+n)*10) / 10}
		}
		theirs[o.id] = &Intro{From: math.Round(c*10) / 10, To: math.Round((c+n)*10) / 10}
	}
	l.finishExtra(x, v.Made, func(v *Video) {
		v.Heard = v.Made + " " + v.Print
		if v.Intro == nil || !v.Intro.Own {
			v.Intro = found
		}
		for id, in := range theirs {
			if o := l.videos[id]; o != nil && o.Intro == nil {
				o.Intro = in
				l.changed(o)
			}
		}
	})
}

// setIntro is someone saying where the opening is, or that there's none; without anything, it's looked for again.
func (s *Server) setIntro(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.mine(r, p)
	if err != nil {
		return err
	}
	var in struct{ From, To *float64 }
	if err := read(w, r, &in); err != nil {
		return err
	}
	return s.change(w, p, v.ID, func(v *Video) error {
		if v.Result == nil {
			return errors.New("the video has to be ready first")
		}
		if in.From == nil || in.To == nil {
			v.Intro, v.Heard = nil, ""
			return nil
		}
		if *in.To != 0 && (*in.From < 0 || *in.To > v.Result.Duration+1 || *in.To-*in.From < 1) {
			return fmt.Errorf("the opening has to end after it begins")
		}
		v.Intro = &Intro{From: *in.From, To: *in.To, Own: true}
		return nil
	})
}
