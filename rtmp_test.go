package main

import (
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func obsSite(t *testing.T, dir string) (*site, func()) {
	t.Helper()
	s, end := open(t, dir)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	in, err := net.Listen("tcp", "127.0.0.1:0") // through the relay, as on a server
	if err != nil {
		t.Fatal(err)
	}
	go relay(in, ln.Addr().String())
	s.lib.mu.Lock()
	s.lib.obsAddress = "rtmp://" + in.Addr().String() + "/live"
	s.lib.mu.Unlock()
	go s.lib.ServeRTMP(ln)
	return s, func() { in.Close(); ln.Close(); end() }
}

// obsSend streams like OBS does, in real time.
// obsClip sends a picture that was made before: 4K can't be made as fast as it's sent on every computer.
func obsClip(t *testing.T, to, clip, seconds string) *exec.Cmd {
	t.Helper()
	return obsRun(t, "-v", "error", "-re", "-stream_loop", "-1", "-i", clip, "-t", seconds, "-c", "copy", "-f", "flv", to)
}

func obsSend(t *testing.T, to, size, seconds string, codec ...string) *exec.Cmd {
	t.Helper()
	a := append([]string{"-v", "error", "-re", "-f", "lavfi", "-i", "testsrc2=s=" + size + ":r=30", "-re", "-f", "lavfi", "-i", "sine", "-t", seconds}, codec...)
	return obsRun(t, append(a, "-c:a", "aac", "-f", "flv", to)...)
}

func obsRun(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	c := exec.Command("ffmpeg", args...)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	return c
}

var obsH264 = []string{"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-g", "60", "-b:v", "3M", "-profile:v", "main"}

func (s *site) lives(who string) (out []map[string]any) {
	var all struct{ Lives []map[string]any }
	s.must(who, "GET", "/api/all", "", 200, &all)
	return all.Lives
}

func wait(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(25 * time.Second); !f(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never:", what)
		}
	}
}

func TestOBS(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, end := obsSite(t, dir)
	defer end()
	for _, who := range []string{"alice", "bob", "carol", "boss:admins"} {
		s.do(who, "GET", "/api/all", nil, nil)
	}
	var got struct{ Key, Address string }
	s.must("alice", "PUT", "/api/obs", `{"title":"Match","record":true,"only":["bob"]}`, 200, &got)
	key := got.Key
	s.must("alice", "GET", "/api/obs", "", 200, &got)
	if len(key) < 20 || got.Address == "" {
		t.Fatalf("%q %q", key, got.Address)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "people.json")); strings.Contains(string(b), key) {
		t.Error("the key is kept as it is")
	}
	// Saving again keeps the key and doesn't show it.
	var again struct{ Key string }
	if s.must("alice", "PUT", "/api/obs", `{"title":"Match","record":true,"only":["bob"]}`, 200, &again); again.Key != "" {
		t.Error("shown again")
	}

	if err := obsSend(t, got.Address+"/wrong", "640x360", "2", obsH264...).Wait(); err == nil || len(s.lives("alice")) != 0 {
		t.Error("a wrong key is taken", err)
	}

	// 4K is passed on as it is, with 1080p next to it.
	clip := filepath.Join(t.TempDir(), "4k.mp4")
	if err := os.WriteFile(clip, clipOf(t, "4k.mp4", append([]string{"-t", "2", "-vf", "scale=3840:2160", "-c:a", "aac"}, obsH264...)...), 0o600); err != nil {
		t.Fatal(err)
	}
	first := obsClip(t, got.Address+"/"+key, clip, "60")
	wait(t, "live", func() bool { x := s.lives("bob"); return len(x) == 1 && x[0]["ready"] == true })
	x := s.lives("bob")[0]
	id := x["id"].(string)
	if x["width"] != 3840.0 || x["title"] != "Match" || len(s.lives("carol")) != 0 {
		t.Errorf("%v, and carol: %v", x, s.lives("carol"))
	}
	for f, want := range map[string]string{"s0": "3840,2160", "s1": "1920,1080"} {
		out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "stream=width,height", "-of", "csv=p=0", filepath.Join(dir, "live", id, f+".m3u8")).CombinedOutput()
		if err != nil || !strings.HasPrefix(string(out), want) {
			t.Errorf("%s: %v %s", f, err, out)
		}
	}
	b, _ := os.ReadFile(filepath.Join(dir, "live", id, "index.m3u8"))
	if !strings.Contains(string(b), `RESOLUTION=3840x2160,CODECS="avc1.42`) {
		t.Errorf("%s", b)
	}
	for f, want := range map[string]int{"s0.m3u8": 200, "s1.m3u8": 200, "init_1.mp4": 200, "s2.m3u8": 404, "source": 404} {
		if c := s.do("bob", "GET", "/live/"+id+"/"+f, nil, nil); c != want {
			t.Error(f, c)
		}
	}
	if c := s.do("carol", "GET", "/live/"+id+"/s0.m3u8", nil, nil); c != 404 {
		t.Error("carol gets", c)
	}
	// The key works once at a time.
	if obsSend(t, got.Address+"/"+key, "640x360", "2", obsH264...).Wait() == nil {
		t.Error("two at once")
	}

	// The line breaks: it goes on where it was when OBS is back.
	time.Sleep(time.Second)
	_ = first.Process.Kill()
	_ = first.Wait()
	time.Sleep(1500 * time.Millisecond)
	if err := obsClip(t, got.Address+"/"+key, clip, "4").Wait(); err != nil {
		t.Error("coming back:", err)
	}
	v := s.until(id, func(v Video) bool { return v.Status == Ready || v.Status == Failed })
	if v.Status != Ready || v.Result.Width != 3840 || v.Title != "Match" || len(v.Only) != 1 || v.Result.Duration < 6.5 || v.Result.FPS < 29 || v.Result.Audio == "" || v.Plan.Mode != "copy" {
		t.Errorf("%+v %+v %+v", v, v.Result, v.Plan)
	}

	// An admin ends it, and OBS can't begin again at once.
	s.must("alice", "PUT", "/api/obs", `{"title":"Second","record":false}`, 200, nil)
	c := obsSend(t, got.Address+"/"+key, "640x360", "60", obsH264...)
	wait(t, "live again", func() bool { return len(s.lives("boss:admins")) == 1 })
	s.must("boss:admins", "DELETE", "/api/live/"+s.lives("boss:admins")[0]["id"].(string), "", 204, nil)
	_ = c.Wait()
	if obsSend(t, got.Address+"/"+key, "640x360", "2", obsH264...).Wait() == nil {
		t.Error("back at once after an admin ended it")
	}
	s.must("alice", "DELETE", "/api/obs", "", 204, nil)
	if _, err := s.lib.obsOwner(key); err == nil {
		t.Error("the key still works")
	}
}

// HEVC doesn't play everywhere, so there's H.264 next to it, live and in the recording.
func TestOBSOtherCodec(t *testing.T) {
	t.Parallel()
	s, end := obsSite(t, t.TempDir())
	defer end()
	var got struct{ Key, Address string }
	s.must("alice", "PUT", "/api/obs", `{"record":true}`, 200, &got)
	s.must("alice", "GET", "/api/obs", "", 200, &got)
	c := obsSend(t, got.Address+"/"+got.Key, "2560x1440", "6", "-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-x265-params", "log-level=error:keyint=30", "-b:v", "3M")
	wait(t, "live", func() bool { x := s.lives("alice"); return len(x) == 1 && x[0]["ready"] == true })
	id := s.lives("alice")[0]["id"].(string)
	out, _ := exec.Command("ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "stream=codec_name,height", "-of", "csv=p=0", s.lib.livePath(id, "s1.m3u8")).CombinedOutput()
	list, _ := os.ReadFile(s.lib.livePath(id, "index.m3u8"))
	if !strings.HasPrefix(string(out), "h264,1080") || !strings.Contains(string(list), `RESOLUTION=2560x1440,CODECS="hvc1.1.6.L`) {
		t.Errorf("%s", list)
		t.Errorf("%s", out)
	}
	_ = c.Wait()
	if v := s.until(id, func(v Video) bool { return v.Status == Ready || v.Status == Failed }); v.Status != Ready || v.Source.Height != 1440 || v.Original == nil || !strings.Contains(v.Original.Video, "HEVC") {
		t.Errorf("%+v %+v", v.Source, v.Original)
	}
}

func TestOBSKeyLapses(t *testing.T) {
	t.Parallel()
	s, end := obsSite(t, t.TempDir())
	defer end()
	var got struct{ Key string }
	s.must("alice", "PUT", "/api/obs", `{}`, 200, &got)
	seen := func(d time.Duration) {
		s.lib.mu.Lock()
		s.lib.people["alice"].OBS.Seen = time.Now().Add(-d)
		s.lib.mu.Unlock()
	}
	if seen(29 * 24 * time.Hour); true {
		if n, err := s.lib.obsOwner(got.Key); n != "alice" || err != nil {
			t.Error(n, err)
		}
	}
	if seen(31 * 24 * time.Hour); true {
		if _, err := s.lib.obsOwner(got.Key); err == nil {
			t.Error("it still works")
		}
	}
	s.do("alice", "GET", "/api/all", nil, nil)
	if _, err := s.lib.obsOwner(got.Key); err != nil {
		t.Error("not after opening Reelhouse:", err)
	}
}

func FuzzAMF(f *testing.F) {
	f.Add(amf("connect", 1.0, fields{{"app", "live"}, {"x", nil}}))
	f.Add([]byte{8, 255, 255, 255, 255, 0, 1, 'a', 10, 255, 255, 255, 255, 5})
	f.Fuzz(func(t *testing.T, b []byte) { _, _ = json.Marshal(len(amfRead(b))) })
}

// Whatever comes in, it ends without a stream and without taking the program down.
func FuzzRTMP(f *testing.F) {
	hello := append([]byte{3}, make([]byte, 3072)...)
	f.Add(append(hello, 3, 0, 0, 0, 0, 0, 25, 20, 0, 0, 0, 0, 2, 0, 7, 'c', 'o', 'n', 'n', 'e', 'c', 't', 0, 63, 240, 0, 0, 0, 0, 0, 0, 5, 5, 5, 5, 5, 5))
	f.Add(append(hello, 2, 0, 0, 0, 0, 0, 4, 1, 0, 0, 0, 0, 255, 255, 255, 255))
	f.Fuzz(func(t *testing.T, b []byte) {
		a, c := net.Pipe()
		k := &call{lib: &Library{people: map[string]*Member{}, lives: map[string]*Live{}}, c: a, r: newReader(a), size: 128, parts: map[uint32]*part{}}
		go func() {
			buf := make([]byte, 4096)
			for {
				if _, err := c.Read(buf); err != nil {
					return
				}
			}
		}()
		go func() { _, _ = c.Write(b); c.Close() }()
		defer c.Close()
		if k.talk() == nil || k.live != nil {
			t.Error("it went on")
		}
		a.Close()
	})
}
