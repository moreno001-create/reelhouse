package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func init() { liveQuiet, liveLinger = 4*time.Second, time.Second }

func TestLive(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, end := open(t, dir)
	const boss = "boss:admins"
	for _, who := range []string{"alice", "bob", "carol", boss} {
		s.do(who, "GET", "/api/all", nil, nil)
	}
	film := clipOf(t, "a.webm", "-t", "8", "-vf", "scale=640:360", "-c:v", "libvpx", "-deadline", "realtime", "-g", "60", "-c:a", "libopus")
	var pieces [][]byte
	for b := film; len(b) > 0; {
		n := min(len(b), len(film)/12+1)
		pieces, b = append(pieces, b[:n]), b[n:]
	}
	begin := func(body string) string {
		t.Helper()
		var r struct{ ID string }
		s.must("alice", "POST", "/api/live", body, 201, &r)
		return r.ID
	}
	send := func(id string, n int) int {
		return s.do("alice", "PUT", fmt.Sprintf("/api/live/%s/%d", id, n), pieces[n], nil)
	}
	until := func(what string, f func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !f(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("never:", what)
			}
		}
	}
	sees := func(who, id string) int { return s.do(who, "GET", "/live/"+id+"/index.m3u8", nil, nil) }

	id := begin(`{"title":"Garden","record":true,"only":["bob"],"width":640,"height":360}`)
	if c := s.do("bob", "PUT", "/api/live/"+id+"/0", pieces[0], nil); c != 404 {
		t.Error("someone else sent a piece", c)
	}
	if c := send(id, 1); c != 409 {
		t.Error("a piece too early", c)
	}
	for n := range pieces {
		for range 2 { // the second as if the answer got lost
			if c := send(id, n); c != 200 {
				t.Fatal("piece", n, c)
			}
		}
	}
	until("something to see", func() bool {
		s.lib.mu.Lock()
		defer s.lib.mu.Unlock()
		return s.lib.lives[id].Ready
	})
	for who, want := range map[string]int{"alice": 200, "bob": 200, boss: 200, "carol": 404, "": 401} {
		if c := sees(who, id); c != want {
			t.Errorf("%q: %d, not %d", who, c, want)
		}
		var all struct{ Lives []struct{ ID string } }
		if who != "" {
			s.must(who, "GET", "/api/all", "", 200, &all)
			if (len(all.Lives) == 1) != (want == 200) {
				t.Errorf("%q is told %v", who, all.Lives)
			}
		}
	}
	for _, f := range []string{"source", "live.json", "..%2Flive.json", "p1.m4s"} {
		if c := s.do("alice", "GET", "/live/"+id+"/"+f, nil, nil); c != 404 {
			t.Error(f, c)
		}
	}
	s.lib.mu.Lock()
	for name, want := range map[string]bool{"bob": true, "carol": false, "boss": false} {
		b, _ := json.Marshal(s.lib.people[name].News)
		if strings.Contains(string(b), "Garden") != want {
			t.Errorf("%s's news: %s", name, b)
		}
	}
	s.lib.mu.Unlock()
	if c := s.do("bob", "DELETE", "/api/live/"+id, nil, nil); c != 404 {
		t.Error("someone else ended it", c)
	}
	s.must("alice", "DELETE", "/api/live/"+id, "", 204, nil)
	v := s.until(id, func(v Video) bool { return v.Status == Ready || v.Status == Failed })
	if v.Status != Ready || v.Title != "Garden" || v.Owner != "alice" || len(v.Only) != 1 || v.Result.Duration < 7 || v.Result.Duration > 9 || v.Result.Audio == "" {
		t.Fatalf("%+v %+v", v, v.Result)
	}
	gone := func(id string) func() bool {
		return func() bool { _, err := os.Stat(filepath.Join(dir, "live", id)); return os.IsNotExist(err) }
	}
	until("tidied", gone(id))

	// Not recorded, and left alone: it ends by itself and leaves nothing.
	id = begin(`{"width":640,"height":360}`)
	send(id, 0)
	until("ended", gone(id))
	if _, ok := s.lib.Get(id); ok {
		t.Error("it was kept")
	}
	if c := send(id, 1); c != 404 {
		t.Error("a piece after the end", c)
	}

	// The program stops halfway: what was recorded is there after it starts.
	id = begin(`{"title":"Cut off","record":true,"width":640,"height":360}`)
	for n := range 6 {
		send(id, n)
	}
	s.lib.mu.Lock()
	x := s.lib.lives[id]
	s.lib.mu.Unlock()
	x.feed.Lock()
	x.closed = true
	x.pipe.Close()
	x.feed.Unlock()
	<-x.done
	end()
	s, end = open(t, dir)
	defer end()
	if v := s.until(id, func(v Video) bool { return v.Status == Ready || v.Status == Failed }); v.Status != Ready || v.Title != "Cut off" || v.Result.Duration < 2 {
		t.Errorf("%+v %+v", v, v.Result)
	}
	if !gone(id)() {
		t.Error("the recording is there twice")
	}
}

// What comes in is only ever read as a film: not as a list that names files on the server.
func TestLiveOnlyFilms(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, end := open(t, dir)
	defer end()
	secret := filepath.Join(dir, "secret.ts")
	if err := os.WriteFile(secret, clipOf(t, "s.ts", "-t", "3", "-c:v", "libx264", "-preset", "ultrafast", "-f", "mpegts"), 0o600); err != nil {
		t.Fatal(err)
	}
	var r struct{ ID string }
	s.must("alice", "POST", "/api/live", `{"width":640,"height":360}`, 201, &r)
	list := "#EXTM3U\n#EXT-X-TARGETDURATION:3\n#EXTINF:3,\nfile://" + secret + "\n#EXT-X-ENDLIST\n"
	s.do("alice", "PUT", "/api/live/"+r.ID+"/0", append([]byte(list), bytes.Repeat([]byte("\n"), 3<<20)...), nil)
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	s.lib.mu.Lock()
	x := s.lib.lives[r.ID]
	s.lib.mu.Unlock()
	if x != nil {
		select {
		case <-x.done:
		case <-ctx.Done():
			t.Error("it's still being read")
		}
	}
	if _, err := os.Stat(s.lib.livePath(r.ID, "index.m3u8")); err == nil {
		t.Error("a file of the server is shown")
	}
}

func TestLiveSize(t *testing.T) {
	for in, want := range map[[2]int][2]int{{1920, 1080}: {1920, 1080}, {1080, 1920}: {1080, 1920}, {3840, 2160}: {1920, 1080}, {641, 361}: {640, 360}, {5120, 1440}: {2560, 720}, {0, 0}: {1280, 720}} {
		if w, h := liveSize(in[0], in[1]); w != want[0] || h != want[1] {
			t.Errorf("%v: %dx%d", in, w, h)
		}
	}
}
