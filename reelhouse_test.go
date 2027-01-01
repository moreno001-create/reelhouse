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
	"sync"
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
	go func() {
		var both sync.WaitGroup
		both.Go(func() { lib.Run(ctx) })
		both.Go(func() { lib.RunStreams(ctx) })
		both.Go(func() { lib.RunExtras(ctx) })
		both.Wait()
		close(done)
	}()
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
	t.Parallel()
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
	got, _, _, err := s.lib.Piece(u, Person{Name: u.Owner}, int64(half), io.MultiReader(bytes.NewReader(b[half:half+100]), broken{}))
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
	t.Parallel()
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

func streamed(v Video) bool {
	return v.Status == Ready && v.Streams != nil && v.Streams.Status != Queued && v.Streams.Status != Making
}

func TestStreams(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, end := open(t, dir)
	// A copied video, whose own key frames (every 3 seconds) decide where the pieces start.
	b := clipOf(t, "a.mp4", "-t", "13", "-vf", "scale=1920:1080", "-c:v", "libx264", "-preset", "ultrafast", "-g", "90", "-pix_fmt", "yuv420p", "-c:a", "mp3")
	id := s.upload("alice", "a.mp4", b, "")
	v := s.until(id, streamed)
	st := v.Streams
	if st.Status != Ready || len(st.Qualities) != 3 || st.Qualities[0].Height != 1080 || st.Qualities[1].Height != 720 || st.Qualities[2].Height != 480 || st.Size == 0 {
		t.Fatalf("%+v", st)
	}
	if !(st.Qualities[0].Bitrate > st.Qualities[1].Bitrate && st.Qualities[1].Bitrate > st.Qualities[2].Bitrate) {
		t.Errorf("data rates %+v", st.Qualities)
	}
	get := func(who, file string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/media/"+id+"/hls/"+file, nil)
		if who != "" {
			r.Header.Set("Remote-User", who)
		}
		r.Header.Set("Range", "bytes=0-9")
		w := httptest.NewRecorder()
		s.h.ServeHTTP(w, r)
		return w
	}
	if w := get("bob", st.Version+"/1.mp4"); w.Code != 206 || w.Body.Len() != 10 {
		t.Fatal(w.Code)
	}
	for _, c := range []struct {
		who, file string
		want      int
	}{{"", st.Version + "/master.m3u8", 401}, {"bob", "old/master.m3u8", 404}, {"bob", st.Version + "/..%2Fsource", 404}, {"bob", st.Version + "/video.json", 404}} {
		if w := get(c.who, c.file); w.Code != c.want {
			t.Errorf("%s: %d", c.file, w.Code)
		}
	}
	// Every quality's pieces start at the same moments, and the middle one comes first.
	master, _ := os.ReadFile(s.lib.path(id, "hls/master.m3u8"))
	if i, j := bytes.Index(master, []byte("\n1.m3u8")), bytes.Index(master, []byte("\n0.m3u8")); i < 0 || j < i || bytes.Count(master, []byte("CODECS=")) != 3 {
		t.Errorf("%s", master)
	}
	var first []float64
	for i := range 3 {
		list, _ := os.ReadFile(s.lib.path(id, fmt.Sprintf("hls/%d.m3u8", i)))
		var at []float64
		for _, l := range strings.Split(string(list), "\n") {
			if m := pieceRe.FindStringSubmatch(l); m != nil {
				at = append(at, number(m[1]))
			}
		}
		if i == 0 {
			first = at
		}
		if len(at) < 2 || len(at) != len(first) {
			t.Fatalf("pieces %v and %v", at, first)
		}
		for k := range at {
			if d := at[k] - first[k]; d > 0.05 || d < -0.05 {
				t.Errorf("pieces %v and %v", at, first)
			}
		}
		in, err := probe(context.Background(), s.lib.path(id, fmt.Sprintf("hls/%d.mp4", i)), "x.mp4")
		if err != nil || in.videoCodec != "h264" || in.audioCodec != "aac" || in.Duration < 12.5 || in.Duration > 13.5 {
			t.Errorf("quality %d: %+v %v", i, in, err)
		}
	}
	// Removed, by who may; then made again, cut off by a restart, and made after it.
	if c := s.do("bob", "DELETE", "/api/videos/"+id+"/streams", nil, nil); c != 403 {
		t.Fatal(c)
	}
	if c := s.do("alice", "DELETE", "/api/videos/"+id+"/streams", nil, nil); c != 200 {
		t.Fatal(c)
	}
	if _, err := os.Stat(s.lib.path(id, "hls")); err == nil {
		t.Fatal("still there")
	}
	_ = s.do("alice", "POST", "/api/videos/"+id+"/streams", nil, nil)
	s.until(id, func(v Video) bool { return v.Streams.Status == Making })
	end()
	s, end = open(t, dir)
	defer end()
	if v := s.until(id, streamed); v.Streams.Status != Ready {
		t.Fatalf("%+v", v.Streams)
	}
	// The trash stops it, and taking it out goes on.
	_ = s.do("alice", "POST", "/api/videos/"+id+"/streams", nil, nil)
	s.until(id, func(v Video) bool { return v.Streams.Status == Making })
	_ = s.do("alice", "POST", "/api/videos/"+id+"/trash", nil, nil)
	_ = s.do("alice", "POST", "/api/videos/"+id+"/restore", nil, nil)
	if v := s.until(id, streamed); v.Streams.Status != Ready {
		t.Fatalf("%+v", v.Streams)
	}
	if left, _ := filepath.Glob(s.lib.path(id, "hls-*")); len(left) != 0 {
		t.Error("left behind", left)
	}
	// A small video has no other qualities, and one without sound works.
	small := s.upload("alice", "s.mp4", clipOf(t, "s.mp4", "-t", "2", "-c:v", "libx264", "-pix_fmt", "yuv420p"), "")
	if v := s.until(small, streamed); v.Streams.Status != None {
		t.Errorf("%+v", v.Streams)
	}
	quiet := s.upload("alice", "q.mov", clipOf(t, "q.mov", "-t", "3", "-an", "-vf", "scale=720:1280,setsar=1", "-c:v", "mpeg4", "-q:v", "2"), "")
	if v := s.until(quiet, streamed); v.Streams.Status != Ready || v.Streams.Qualities[1].Width != 480 || v.Streams.Qualities[1].Height != 852 {
		t.Errorf("%+v", v.Streams)
	}
}

// as asks with everything Homeport would say about someone: "" is a guest; public is the site being open to anyone.
func (s *site) as(who string, public bool, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if who != "" {
		r.Header.Set("Remote-User", who)
	}
	if public {
		r.Header.Set("Remote-Access", "public")
	}
	r.Header.Set("X-Reelhouse", "1")
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, r)
	return w
}

func TestGuestsAndShareLinks(t *testing.T) {
	t.Parallel()
	s, end := open(t, t.TempDir())
	defer end()
	clip := clipOf(t, "secret name.mp4", "-t", "2", "-vf", "scale=1280:720", "-c:v", "libx264", "-pix_fmt", "yuv420p")
	shown, hidden := s.upload("alice", "shown.mp4", clip, ""), s.upload("alice", "hidden.mp4", clip, `,"private":true`)
	v := s.until(shown, streamed)
	h := s.until(hidden, streamed)
	hls := func(v Video) string { return "/media/" + v.ID + "/hls/" + v.Streams.Version + "/master.m3u8" }

	// Guests: nothing when the site isn't public; the videos that aren't for accounts only when it is; never a change.
	for _, c := range []struct {
		public       bool
		method, path string
		want         int
	}{
		{false, "GET", "/api/all", 401}, {false, "GET", "/api/events", 401}, {false, "GET", "/media/" + shown + "/video.mp4", 401}, {false, "GET", hls(v), 401}, {false, "GET", "/media/" + shown + "/picture.jpg", 401},
		{true, "GET", "/api/all", 200}, {true, "GET", "/media/" + shown + "/video.mp4", 200}, {true, "GET", hls(v), 200}, {true, "GET", "/media/" + shown + "/picture.jpg", 200},
		{true, "GET", "/media/" + hidden + "/video.mp4", 404}, {true, "GET", hls(h), 404}, {true, "GET", "/media/" + hidden + "/picture.jpg", 404},
		{true, "GET", "/media/" + shown + "/source", 401}, {true, "POST", "/api/uploads", 401}, {true, "PATCH", "/api/videos/" + shown, 401}, {true, "POST", "/api/videos/" + shown + "/trash", 401},
		{true, "DELETE", "/api/videos/" + shown, 401}, {true, "POST", "/api/videos/" + shown + "/share", 401}, {true, "POST", "/api/videos/" + shown + "/convert", 401}, {true, "DELETE", "/api/videos/" + shown + "/streams", 401},
	} {
		if w := s.as("", c.public, c.method, c.path, `{"title":"x"}`); w.Code != c.want {
			t.Errorf("a guest, public %v: %s %s gave %d, not %d", c.public, c.method, c.path, w.Code, c.want)
		}
	}
	list := s.as("", true, "GET", "/api/all", "").Body.String()
	if !strings.Contains(list, shown) || strings.Contains(list, hidden) || strings.Contains(list, "alice") || strings.Contains(list, "shown.mp4") || strings.Contains(list, `"free"`) {
		t.Errorf("a guest is told %s", list)
	}
	if list := s.as("bob", true, "GET", "/api/all", "").Body.String(); !strings.Contains(list, hidden) {
		t.Error("someone with an account sees every video")
	}

	// A share link: only for who may change the video, and it opens that video alone, also one for accounts only.
	if w := s.as("bob", false, "POST", "/api/videos/"+hidden+"/share", ""); w.Code != 403 {
		t.Fatal(w.Code)
	}
	var made Video
	_ = json.Unmarshal(s.as("alice", false, "POST", "/api/videos/"+hidden+"/share", "").Body.Bytes(), &made)
	if made.Share == nil || !tokenRe.MatchString(made.Share.Token) {
		t.Fatalf("%+v", made.Share)
	}
	link := "/s/" + made.Share.Token
	if body := s.as("bob", false, "GET", "/api/all", "").Body.String(); strings.Contains(body, made.Share.Token) {
		t.Error("the link is told to someone who can't make one")
	}
	all := []string{link + "/info", link + "/" + hidden + "/video.mp4", link + "/" + hidden + "/picture.jpg", link + "/" + hidden + "/hls/" + h.Streams.Version + "/master.m3u8", link + "/" + hidden + "/hls/" + h.Streams.Version + "/0.mp4"}
	for _, p := range all {
		if w := s.as("", false, "GET", p, ""); w.Code != 200 || w.Header().Get("X-Robots-Tag") == "" {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	if info := s.as("", false, "GET", link+"/info", "").Body.String(); strings.Contains(info, "alice") || strings.Contains(info, made.Share.Token) || strings.Contains(info, "hidden.mp4") {
		t.Errorf("a link tells %s", info)
	}
	for _, p := range []string{link, "/open/share.js", "/open/player.js", "/open/stats.js", "/open/hls/hls.js", "/open/style.css"} {
		if w := s.as("", false, "GET", p, ""); w.Code != 200 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	for _, p := range []string{link + "/" + hidden + "/source", link + "/" + shown + "/video.mp4", link + "/" + hidden + "/hls/" + h.Streams.Version + "/..%2Fsource", "/s/" + strings.Repeat("a", 26) + "/info", "/s/-/info", "/open/../main.go"} {
		if w := s.as("", false, "GET", p, ""); w.Code == 200 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	// It stops with the trash, works again out of it, and is over once it's turned off; the next one is another.
	_ = s.as("alice", false, "POST", "/api/videos/"+hidden+"/trash", "")
	if w := s.as("", false, "GET", all[1], ""); w.Code != 404 {
		t.Error("a deleted video still plays", w.Code)
	}
	_ = s.as("alice", false, "POST", "/api/videos/"+hidden+"/restore", "")
	if w := s.as("", false, "GET", all[1], ""); w.Code != 200 {
		t.Error("restored", w.Code)
	}
	_ = s.as("alice", false, "DELETE", "/api/videos/"+hidden+"/share", "")
	for _, p := range all {
		if w := s.as("", false, "GET", p, ""); w.Code != 404 {
			t.Errorf("%s still works: %d", p, w.Code)
		}
	}
	_ = json.Unmarshal(s.as("alice", false, "POST", "/api/videos/"+hidden+"/share", "").Body.Bytes(), &made)
	if "/s/"+made.Share.Token == link {
		t.Error("the same link came back")
	}

	// Live news: a guest hears that a video is gone when it becomes private, and nothing about the private one.
	heard := make(chan []byte, 50)
	s.lib.events.mu.Lock()
	s.lib.events.subs[heard] = Person{Guest: true, Public: true}
	s.lib.events.mu.Unlock()
	_ = s.as("alice", true, "PATCH", "/api/videos/"+hidden, `{"title":"Very private"}`)
	_ = s.as("alice", true, "PATCH", "/api/videos/"+shown, `{"title":"Fine"}`)
	_ = s.as("alice", true, "PATCH", "/api/videos/"+shown, `{"private":true}`)
	var news string
	for len(heard) > 0 {
		news += string(<-heard)
	}
	if strings.Contains(news, "Very private") || !strings.Contains(news, "Fine") || strings.Contains(news, "alice") || !strings.Contains(news, "event: gone\ndata: {\"id\":\""+shown) {
		t.Errorf("a guest hears %s", news)
	}
}
