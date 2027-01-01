package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNightHours(t *testing.T) {
	for _, x := range []struct {
		n    Night
		in   []int
		outs []int
	}{{Night{22, 7}, []int{22, 23, 0, 6}, []int{7, 12, 21}}, {Night{1, 6}, []int{1, 5}, []int{0, 6, 23}}} {
		for _, h := range x.in {
			if !x.n.has(h) {
				t.Error(x.n, h)
			}
		}
		for _, h := range x.outs {
			if x.n.has(h) {
				t.Error(x.n, h)
			}
		}
	}
}

// can is must, for what others may do as well.
func (s *site) can(who, method, path, body string, want int, out any) {
	s.t.Helper()
	if c := s.do(who, method, path, []byte(body), out); c != want {
		s.t.Errorf("%s %s: %d, not %d", method, path, c, want)
	}
}

// at makes it some hour for the library.
func (s *site) at(hour int) {
	s.lib.mu.Lock()
	s.lib.clock = func() time.Time { return time.Date(2026, 6, 1, hour, 30, 0, 0, time.Local) }
	s.lib.mu.Unlock()
}

func TestLine(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, end := open(t, dir)
	const boss = "boss:admins"
	s.sees(boss)
	s.at(12)
	s.must("alice", "PUT", "/api/night", `{"night":{"from":22,"to":7}}`, 403, nil)
	s.must(boss, "PUT", "/api/night", `{"night":{"from":22,"to":22}}`, 400, nil)
	s.must(boss, "PUT", "/api/night", `{"night":{"from":22,"to":7}}`, 204, nil)

	// By day a video that plays already is done at once; the ones to convert wait.
	easy := s.upload("alice", "easy.mp4", h264(t, "2"), "")
	s.until(easy, func(v Video) bool { return v.Status == Ready && v.Preview != nil })
	var ids []string
	for i, who := range []string{"alice", "alice", "bob"} {
		ids = append(ids, s.upload(who, fmt.Sprintf("%d.mkv", i), clipOf(t, "x.mkv", "-t", fmt.Sprint(2+i), "-c:v", "mpeg4", "-c:a", "aac"), ""))
		s.until(ids[i], func(v Video) bool { return v.Status == Queued })
	}
	time.Sleep(300 * time.Millisecond)
	for _, id := range ids {
		if v, _ := s.lib.Get(id); v.Status != Queued {
			t.Error("it doesn't wait for the night:", v.Status)
		}
	}
	if v, _ := s.lib.Get(easy); v.Streams.Status != Queued {
		t.Error("its copies don't wait:", v.Streams.Status)
	}
	// Asked for now.
	s.must("bob", "POST", "/api/videos/"+ids[1]+"/first", "", 403, nil)
	s.must("alice", "POST", "/api/videos/"+ids[1]+"/first", "", 200, nil)
	s.until(ids[1], func(v Video) bool { return v.Status == Ready })
	if v, _ := s.lib.Get(ids[0]); v.Status != Queued {
		t.Error("another went along:", v.Status)
	}
	s.must("alice", "POST", "/api/videos/"+ids[1]+"/first", "", 400, nil)

	// All at once, but only one's own.
	var r struct{ N int }
	s.must("alice", "POST", "/api/line", `{"do":"stop"}`, 200, &r)
	a, _ := s.lib.Get(ids[0])
	b, _ := s.lib.Get(ids[2])
	if r.N != 1 || a.Status != Failed || a.Error != wasStopped || b.Status != Queued {
		t.Error(r.N, a.Status, b.Status)
	}
	s.must("alice", "POST", "/api/line", `{"do":"again"}`, 200, &r)
	if a, _ = s.lib.Get(ids[0]); r.N != 1 || a.Status != Queued {
		t.Error(r.N, a.Status)
	}
	s.can(boss, "POST", "/api/line", `{"do":"stop"}`, 200, &r)
	s.can(boss, "POST", "/api/line", `{"do":"again"}`, 200, &r)
	if r.N != 2 {
		t.Error("an admin starts", r.N)
	}
	s.can(boss, "POST", "/api/line", `{"do":"again","hidden":true}`, 403, nil)
	s.can(boss, "POST", "/api/line", `{"do":"x"}`, 400, nil)
	s.can(boss, "POST", "/api/line", `{"do":"stop-copies"}`, 200, &r)
	if v, _ := s.lib.Get(easy); v.Streams.Status != None {
		t.Error(v.Streams.Status)
	}

	// The night comes; the hours are kept over a restart.
	end()
	s, end = open(t, dir)
	defer end()
	if n := s.lib.night(); n == nil || n.From != 22 {
		t.Fatal(n)
	}
	s.at(23)
	s.must(boss, "PUT", "/api/night", `{"night":{"from":22,"to":7}}`, 204, nil) // wakes it
	for _, id := range []string{ids[0], ids[2]} {
		s.until(id, func(v Video) bool { return v.Status == Ready })
	}
	s.must(boss, "PUT", "/api/night", `{}`, 204, nil)
	if s.lib.night() != nil {
		t.Error("it can't be turned off")
	}
}

func TestStopAllWhileConverting(t *testing.T) {
	t.Parallel()
	s, end := open(t, t.TempDir())
	defer end()
	long := clipOf(t, "x.mkv", "-t", "60", "-vf", "scale=1920:1080", "-c:v", "mpeg4", "-c:a", "aac")
	one := s.upload("alice", "one.mkv", long, "")
	s.until(one, func(v Video) bool { return v.Status == Converting })
	two := s.upload("alice", "two.mkv", long[:len(long)-1], "")
	s.until(two, func(v Video) bool { return v.Status == Queued })
	var r struct{ N int }
	s.must("alice", "POST", "/api/line", `{"do":"stop"}`, 200, &r)
	s.until(one, func(v Video) bool { return v.Status == Failed && v.Error == wasStopped })
	time.Sleep(200 * time.Millisecond)
	if v, _ := s.lib.Get(two); r.N != 2 || v.Status != Failed {
		t.Error("the next one began:", r.N, v.Status)
	}
}

func TestDoubles(t *testing.T) {
	t.Parallel()
	s, end := open(t, t.TempDir())
	defer end()
	film := func(ext, seed string, more ...string) []byte {
		f := filepath.Join(t.TempDir(), "x."+ext)
		// Pictures that change, as in a film: another look every second.
		src := fmt.Sprintf("cellauto=s=64x36:r=1:rule=30:seed=%s:full=1,scale=640:360,boxblur=20,fps=25", seed)
		args := append([]string{"-v", "error", "-f", "lavfi", "-i", src, "-t", "20", "-pix_fmt", "yuv420p"}, more...)
		if b, err := runFFmpeg(append(args, f)...); err != nil {
			t.Fatal(string(b))
		}
		b, _ := os.ReadFile(f)
		return b
	}
	a := film("mp4", "1", "-c:v", "libx264", "-g", "25")
	same, small, other := s.upload("alice", "a.mp4", a, ""), s.upload("bob", "smaller.mkv", film("mkv", "1", "-c:v", "libx265", "-x265-params", "log-level=error", "-crf", "34", "-vf", "scale=426:240", "-g", "25"), ""), s.upload("alice", "other.mp4", film("mp4", "2", "-c:v", "libx264", "-g", "25"), "")
	again := s.upload("alice", "a again.mp4", a, "")
	for _, id := range []string{same, small, other, again} {
		s.until(id, func(v Video) bool { return v.Preview != nil && v.Preview.Count > 0 })
	}
	var r struct {
		Groups []doubleGroup
		Later  int
	}
	s.must("alice", "GET", "/api/doubles", "", 200, &r)
	if len(r.Groups) != 1 || len(r.Groups[0].Videos) != 3 || r.Groups[0].Same || slices.Contains(r.Groups[0].Videos, other) || r.Later != 0 {
		t.Errorf("%+v", r)
	}
	s.must("carol", "GET", "/api/doubles", "", 200, &r)
	if len(r.Groups) != 0 {
		t.Error("carol can't do anything with them", r)
	}
	s.must("bob", "POST", "/api/videos/"+small+"/trash", "", 200, nil)
	s.must("alice", "GET", "/api/doubles", "", 200, &r)
	if len(r.Groups) != 1 || len(r.Groups[0].Videos) != 2 || !r.Groups[0].Same {
		t.Errorf("%+v", r)
	}
	s.must("alice", "GET", "/api/doubles?hidden=1", "", 403, nil)
}

func TestTrouble(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, end := open(t, dir)
	s.sees("bob")
	s.sees("carol")
	id := s.upload("alice", "b.mp4", h264(t, "2.5"), `,"only":["bob"]`)
	s.until(id, streamed)
	steps, _ := json.Marshal(slices.Repeat([]string{"loads\nx"}, 100))
	body := `{"video":"` + id + `","what":"It stopped.\nx","steps":` + string(steps) + `}`
	s.must("carol", "POST", "/api/trouble", body, 404, nil)
	s.must("bob", "POST", "/api/trouble", body, 204, nil)
	s.must("bob", "GET", "/api/trouble", "", 403, nil)
	end()
	s, end = open(t, dir)
	defer end()
	var l []Trouble
	s.must("root:admins", "GET", "/api/trouble", "", 200, &l)
	if len(l) != 1 || l[0].Title != "b" || len(l[0].Steps) != 60 || strings.Contains(l[0].What+l[0].Steps[0], "\n") {
		t.Errorf("%+v", l)
	}
	if c := s.do("", "POST", "/api/trouble", []byte(body), nil); c < 400 || c == http.StatusNotFound {
		t.Error("without an account:", c)
	}
}

func runFFmpeg(args ...string) ([]byte, error) {
	return exec.Command("ffmpeg", args...).CombinedOutput()
}
