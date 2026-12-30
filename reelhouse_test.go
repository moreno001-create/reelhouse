package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type site struct {
	t   *testing.T
	lib *Library
	h   http.Handler
}

func open(t *testing.T, dir string) (*site, func()) {
	t.Helper()
	lib, err := OpenLibrary(dir, 4, 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { lib.Run(ctx); close(done) }()
	end := func() { stop(); <-done }
	return &site{t, lib, (&Server{lib: lib}).Handler()}, end
}

func (s *site) do(who, method, path string, body []byte, out any) int {
	s.t.Helper()
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	name, groups, _ := strings.Cut(who, ":")
	if name != "" {
		r.Header.Set("Remote-User", name)
		r.Header.Set("Remote-Groups", groups)
	}
	r.Header.Set("X-Reelhouse", "1")
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, r)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			s.t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
	}
	return w.Code
}

func (s *site) begin(who, name string, b []byte, extra string) string {
	s.t.Helper()
	var r struct{ ID, Error string }
	if c := s.do(who, "POST", "/api/uploads", fmt.Appendf(nil, `{"name":%q,"size":%d%s}`, name, len(b), extra), &r); c != 201 {
		s.t.Fatal(c, r.Error)
	}
	return r.ID
}

func (s *site) upload(who, name string, b []byte, extra string) string {
	s.t.Helper()
	id := s.begin(who, name, b, extra)
	if c := s.do(who, "PUT", "/api/uploads/"+id+"?at=0", b, nil); c != 200 {
		s.t.Fatal("piece", c)
	}
	return id
}

func (s *site) until(id string, ok func(Video) bool) Video {
	s.t.Helper()
	for end := time.Now().Add(60 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if v, _ := s.lib.Get(id); ok(v) {
			return v
		}
	}
	v, _ := s.lib.Get(id)
	s.t.Fatalf("it never got there: %+v", v)
	return v
}

func settled(v Video) bool { return v.Status == Ready || v.Status == Failed }

func clipOf(t *testing.T, name string, args ...string) []byte {
	t.Helper()
	f := filepath.Join(t.TempDir(), name)
	a := append([]string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=s=640x360:r=30", "-f", "lavfi", "-i", "sine"}, args...)
	if out, err := exec.Command("ffmpeg", append(a, f)...).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	b, _ := os.ReadFile(f)
	return b
}

func TestConversions(t *testing.T) {
	s, end := open(t, t.TempDir())
	defer end()
	short := []string{"-t", "2"}
	cases := []struct {
		file, extra, mode, from, audio string
		w, h                           int
		args                           []string
	}{
		{"hevc.mov", "", "full", "HEVC (H.265)", "AAC", 640, 360, []string{"-c:v", "libx265", "-x265-params", "log-level=error", "-c:a", "aac"}},
		{"h264.mp4", "", "copy", "H.264", "AAC", 640, 360, []string{"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac"}},
		{"sound.mkv", "", "audio", "H.264", "AAC", 640, 360, []string{"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "ac3"}},
		{"vp9.webm", `,"maxShort":0`, "full", "VP9", "AAC", 640, 360, []string{"-c:v", "libvpx-vp9", "-deadline", "realtime", "-c:a", "libopus"}},
		{"ten.mp4", "", "full", "H.264", "AAC", 640, 360, []string{"-c:v", "libx264", "-pix_fmt", "yuv420p10le", "-c:a", "aac"}},
		{"odd.mkv", "", "full", "MPEG-4", "AAC", 340, 638, []string{"-vf", "scale=341:639,setsar=1", "-c:v", "mpeg4", "-c:a", "pcm_s16le"}},
		{"silent.avi", "", "full", "MPEG-4", "", 640, 360, []string{"-an", "-c:v", "mpeg4"}},
	}
	for _, c := range cases {
		id := s.upload("alice", c.file, clipOf(t, c.file, append(short, c.args...)...), c.extra)
		v := s.until(id, settled)
		if v.Status != Ready {
			t.Errorf("%s: %s", c.file, v.Error)
			continue
		}
		if v.Plan.Mode != c.mode || v.Source.Video != c.from || v.Result.Video != "H.264" || v.Result.Audio != c.audio || v.Result.Width != c.w || v.Result.Height != c.h || v.Picture == 0 || v.HasSource {
			t.Errorf("%s: plan %+v source %+v result %+v", c.file, v.Plan, v.Source, v.Result)
		}
	}
	// Made smaller, keeping what was uploaded; then converted again at another size.
	id := s.upload("alice", "big.mp4", clipOf(t, "big.mp4", "-t", "2", "-vf", "scale=1280:720", "-c:v", "libx264", "-pix_fmt", "yuv420p"), `,"maxShort":480,"keepSource":true`)
	if v := s.until(id, settled); v.Status != Ready || v.Result.Height != 480 || !v.HasSource {
		t.Fatalf("%+v %+v", v, v.Result)
	}
	if c := s.do("alice", "POST", "/api/videos/"+id+"/convert", []byte(`{"maxShort":0}`), nil); c != 200 {
		t.Fatal(c)
	}
	if v := s.until(id, settled); v.Result.Height != 720 || v.Plan.Mode != "copy" {
		t.Fatalf("%+v", v.Result)
	}
	// Not a video.
	id = s.upload("alice", "notes.mp4", []byte("hello"), "")
	if v := s.until(id, settled); v.Status != Failed || v.Error == "" {
		t.Fatalf("%+v", v)
	}
	// A playlist mustn't make ffmpeg open other files.
	id = s.upload("alice", "list.mp4", []byte("#EXTM3U\n#EXTINF:1,\n/etc/passwd\n"), "")
	if v := s.until(id, settled); v.Status != Failed {
		t.Fatal("a playlist was accepted")
	}
}

func TestUploadGoesOn(t *testing.T) {
	dir := t.TempDir()
	b := clipOf(t, "a.mp4", "-t", "2", "-c:v", "libx264", "-pix_fmt", "yuv420p")
	s, end := open(t, dir)
	id := s.begin("alice", "../../a_b.mp4", b, "")
	half := len(b) / 2
	if c := s.do("alice", "PUT", "/api/uploads/"+id+"?at=0", b[:half], nil); c != 200 {
		t.Fatal(c)
	}
	// A connection that breaks: what came in counts.
	u := s.lib.Upload(id)
	got, _, err := s.lib.Piece(u, int64(half), io.MultiReader(bytes.NewReader(b[half:half+100]), broken{}))
	if err == nil || got != int64(half+100) {
		t.Fatal(got, err)
	}
	end()
	s, end = open(t, dir) // restarted
	defer end()
	var st struct{ Got int }
	if s.do("alice", "GET", "/api/uploads/"+id, nil, &st); st.Got != half+100 {
		t.Fatal(st)
	}
	if c := s.do("alice", "PUT", "/api/uploads/"+id+"?at=5", b[5:], &st); c != 409 || st.Got != half+100 {
		t.Fatal(c, st)
	}
	for _, m := range []string{"GET", "PUT", "DELETE"} {
		if c := s.do("bob:admins", m, "/api/uploads/"+id+"?at=0", b, nil); c != 404 {
			t.Fatal("someone else's upload", m, c)
		}
	}
	if c := s.do("alice", "PUT", fmt.Sprintf("/api/uploads/%s?at=%d", id, st.Got), b[st.Got:], nil); c != 200 {
		t.Fatal(c)
	}
	if v := s.until(id, settled); v.Status != Ready || v.Title != "a b" || v.File != "a_b.mp4" || v.Source.Size != int64(len(b)) {
		t.Fatalf("%+v", v)
	}
}

type broken struct{}

func (broken) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestRestartStopAndTrash(t *testing.T) {
	dir := t.TempDir()
	long := clipOf(t, "long.mp4", "-t", "40", "-vf", "scale=1920:1080", "-c:v", "mpeg4", "-q:v", "3")
	s, end := open(t, dir)
	id := s.upload("alice", "long.mp4", long, "")
	v := s.until(id, func(v Video) bool { return v.Progress != nil && v.Progress.Percent > 0 })
	if v.Source.Video != "MPEG-4" || v.Plan.Video != "H.264" {
		t.Fatalf("%+v", v)
	}
	end() // stopped halfway: it starts again
	if v, _ := s.lib.Get(id); v.Status != Queued {
		t.Fatal(v.Status)
	}
	s, end = open(t, dir)
	defer end()
	s.until(id, func(v Video) bool { return v.Status == Converting })
	second := s.upload("bob", "second.mp4", long[:], "")
	if v := s.until(second, func(v Video) bool { return v.Status == Queued }); v.Place != 1 {
		t.Fatal(v.Place)
	}
	third := s.upload("bob", "third.mp4", clipOf(t, "third.mp4", "-t", "1", "-c:v", "libx264", "-pix_fmt", "yuv420p"), "")
	s.until(third, func(v Video) bool { return v.Place == 1 }) // nothing to convert: it goes first
	// Who may do what.
	for _, c := range []struct {
		who, method, path string
		want              int
	}{{"bob", "POST", "/stop", 403}, {"bob", "PATCH", "", 403}, {"bob", "POST", "/trash", 403}, {"bob", "GET", "source", 403}, {"", "GET", "source", 401},
		{"alice", "DELETE", "", 400}, {"carol:family,admins", "GET", "source", 200}, {"alice", "POST", "/stop", 200}} {
		p := "/api/videos/" + id + c.path
		if c.path == "source" {
			p = "/media/" + id + "/source"
		}
		if got := s.do(c.who, c.method, p, []byte(`{"title":"x"}`), nil); got != c.want {
			t.Errorf("%+v: %d", c, got)
		}
	}
	if v := s.until(id, settled); v.Status != Failed || !v.HasSource {
		t.Fatalf("%+v", v)
	}
	s.until(second, func(v Video) bool { return v.Status == Converting })
	if c := s.do("carol:admins", "POST", "/api/videos/"+second+"/trash", nil, nil); c != 200 { // an admin, while it's converted
		t.Fatal(c)
	}
	s.until(second, func(v Video) bool { return v.Status == Queued && v.Place == 0 })
	if c := s.do("bob", "POST", "/api/videos/"+second+"/restore", nil, nil); c != 200 {
		t.Fatal(c)
	}
	s.until(second, func(v Video) bool { return v.Status == Converting })
	_ = s.do("bob", "POST", "/api/videos/"+second+"/trash", nil, nil)
	if c := s.do("bob", "DELETE", "/api/videos/"+second, nil, nil); c != 204 {
		t.Fatal(c)
	}
	// The trash is emptied by itself after two weeks, not before.
	_ = s.do("alice", "POST", "/api/videos/"+id+"/trash", nil, nil)
	s.lib.sweepOnce(time.Now().Add(13 * 24 * time.Hour))
	if _, ok := s.lib.Get(id); !ok {
		t.Fatal("too early")
	}
	s.lib.sweepOnce(time.Now().Add(15 * 24 * time.Hour))
	s.until(third, settled)
	_ = s.lib.Erase(third)
	time.Sleep(300 * time.Millisecond)
	if left, _ := os.ReadDir(filepath.Join(dir, "videos")); len(left) != 0 {
		t.Fatal("files left behind", left)
	}
}

func TestDoors(t *testing.T) {
	s, end := open(t, t.TempDir())
	defer end()
	if c := s.do("", "GET", "/api/all", nil, nil); c != 401 {
		t.Fatal(c)
	}
	r := httptest.NewRequest("POST", "/api/uploads", strings.NewReader(`{"name":"a","size":1}`))
	r.Header.Set("Remote-User", "alice")
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("another site could upload in alice's name", w.Code)
	}
	s.lib.minFree = 1 << 60
	if c := s.do("alice", "POST", "/api/uploads", []byte(`{"name":"a","size":1}`), nil); c != 400 {
		t.Fatal("no room", c)
	}
}
