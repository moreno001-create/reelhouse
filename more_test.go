package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/json"
	"math"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSeal(t *testing.T) { // the example of RFC 8291
	d := func(s string) []byte {
		b, err := b64.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	mine, err := ecdh.P256().NewPrivateKey(d("yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := seal([]byte("When I grow up, I want to be a watermelon"), d("BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"), d("BTBZMqHH6r4Tts7J_aSIgg"), mine, d("DGv6ra1nlYgDCS1FRnbzlw"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"; b64.EncodeToString(got) != want {
		t.Errorf("%s", b64.EncodeToString(got))
	}
}

func TestPushTicketAndPlaces(t *testing.T) {
	l, err := OpenLibrary(t.TempDir(), 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	x, err := l.ticket("https://fcm.googleapis.com/fcm/send/abc")
	if err != nil {
		t.Fatal(err)
	}
	jwt, _, _ := strings.Cut(strings.TrimPrefix(x, "vapid t="), ",")
	parts := strings.Split(jwt, ".")
	sig, _ := b64.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(&l.pushKey.PublicKey, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Error("the ticket's signature is wrong")
	}
	again, err := OpenLibrary(l.dir, 1, 0)
	if err != nil || again.pushPublic() != l.pushPublic() {
		t.Error("the key changed", err)
	}
	for u, want := range map[string]bool{"https://fcm.googleapis.com/x": true, "https://web.push.apple.com/x": true, "http://fcm.googleapis.com/x": false, "https://127.0.0.1/x": false,
		"https://fcm.googleapis.com.evil.test/x": false, "https://evilpush.apple.com/x": false, "https://fcm.googleapis.com:8443/x": false, "https://a@fcm.googleapis.com/x": false} {
		if pushable(u) != want {
			t.Error(u)
		}
	}
}

func TestNews(t *testing.T) {
	old := freshWait
	freshWait = 100 * time.Millisecond
	defer func() { freshWait = old }()
	s, end := open(t, t.TempDir())
	defer end()
	news := func(who string) (out []News) {
		var e struct{ News []News }
		if err := json.Unmarshal(s.as(who, false, "GET", "/api/all", "").Body.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		return e.News
	}
	for _, who := range []string{"alice", "bob", "carol"} {
		news(who)
	}
	s.must("carol", "PUT", "/api/news/quiet", `{"quiet":["comment","bogus"]}`, 204, nil)
	id := s.upload("alice", "a.mp4", h264(t, "3", "-r", "5"), `,"only":["bob"]`)
	s.until(id, settled)
	for range 50 {
		if len(news("bob")) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n := news("bob"); len(n) != 1 || n[0].Kind != "new" {
		t.Errorf("%+v", n)
	}
	if n := news("alice"); len(n) != 1 || n[0].Kind != "ready" {
		t.Errorf("%+v", n)
	}
	if n := news("carol"); len(n) != 0 {
		t.Errorf("told about a video for others: %+v", n)
	}
	s.must("alice", "PATCH", "/api/videos/"+id, `{"only":[]}`, 200, nil)
	s.must("carol", "POST", "/api/videos/"+id+"/comments", `{"text":"One"}`, 200, nil)
	s.must("bob", "POST", "/api/videos/"+id+"/comments", `{"text":"Two"}`, 200, nil)
	if a, b, c := news("alice"), news("bob"), news("carol"); len(a) != 3 || len(b) != 1 || len(c) != 0 {
		t.Errorf("%v %v %v", a, b, c)
	}
	s.must("alice", "POST", "/api/news/seen", "", 204, nil)
	if n := news("alice"); slices.ContainsFunc(n, func(x News) bool { return !x.Seen }) {
		t.Errorf("%+v", n)
	}
	s.must("alice", "POST", "/api/news/device", `{"endpoint":"https://127.0.0.1/","p256dh":"x","auth":"y"}`, 400, nil)
}

func TestChaptersCopiesAndSpace(t *testing.T) {
	t.Parallel()
	s, end := open(t, t.TempDir())
	defer end()
	file := h264(t, "12", "-r", "5")
	id := s.upload("alice", "a.mp4", file, `,"keepSource":true`)
	s.until(id, settled)
	s.sees("bob")
	var v Video
	s.must("bob", "PUT", "/api/videos/"+id+"/chapters", `{"chapters":[]}`, 403, nil)
	s.must("alice", "PUT", "/api/videos/"+id+"/chapters", `{"chapters":[{"at":99,"title":"x"}]}`, 400, nil)
	s.must("alice", "PUT", "/api/videos/"+id+"/chapters", `{"chapters":[{"at":8,"title":"End"},{"at":0,"title":"Start"},{"at":4,"title":" Middle "}]}`, 200, &v)
	if len(v.Chapters) != 3 || v.Chapters[1].Title != "Middle" {
		t.Errorf("%+v", v.Chapters)
	}
	if got := moveChapters(v.Chapters, -5, 5); len(got) != 2 || got[0] != (Chapter{0, "Middle"}) || got[1] != (Chapter{3, "End"}) {
		t.Errorf("%+v", got)
	}

	// The same file again: known by what's in it, whatever it's called, to those who may see the video.
	path := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(path, file, 0o600); err != nil {
		t.Fatal(err)
	}
	ask := func(who string) (out []string) {
		b, _ := json.Marshal(map[string]any{"files": []map[string]any{{"name": "other.mp4", "size": len(file), "print": fingerprint(path)}, {"name": "b.mp4", "size": 5, "print": ""}}})
		s.must(who, "POST", "/api/known", string(b), 200, &out)
		return out
	}
	if got := ask("bob"); got[0] != id || got[1] != "" {
		t.Error(got)
	}
	s.sees("carol")
	s.must("alice", "PATCH", "/api/videos/"+id, `{"only":["carol"]}`, 200, nil)
	if got := ask("bob"); got[0] != "" {
		t.Error("someone is told about a video they may not see")
	}

	var sp struct {
		Videos []spaceOf
		Models *int64
	}
	s.must("alice", "GET", "/api/space", "", 200, &sp)
	if len(sp.Videos) != 1 || sp.Videos[0].Plays == 0 || sp.Models != nil {
		t.Errorf("%+v", sp)
	}
	sp.Videos = nil
	s.must("bob", "GET", "/api/space", "", 200, &sp)
	if len(sp.Videos) != 0 {
		t.Errorf("%+v", sp)
	}
}

func TestSmallFilesAndTV(t *testing.T) {
	t.Parallel()
	s, end := open(t, t.TempDir())
	defer end()
	id := s.upload("alice", "a.mp4", clipOf(t, "c.mp4", "-t", "6", "-s", "1920x1080", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-b:v", "6M", "-minrate", "6M"), "")
	v := s.until(id, streamed)
	if len(v.Streams.Qualities) < 2 {
		t.Fatalf("%+v", v.Streams)
	}
	w := s.as("alice", false, "GET", "/media/"+id+"/small/1.mp4", "")
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Disposition"), "p).mp4") {
		t.Fatal(w.Code, w.Header())
	}
	f := filepath.Join(t.TempDir(), "s.mp4")
	if err := os.WriteFile(f, w.Body.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if in, err := probe(context.Background(), f, "s.mp4"); err != nil || in.Height != v.Streams.Qualities[1].Height || math.Abs(in.Duration-6) > 0.3 {
		t.Errorf("%+v %v", in, err)
	}
	for _, x := range []string{"9.mp4", "../video.json", "1.m3u8"} {
		if c := s.as("alice", false, "GET", "/media/"+id+"/small/"+x, "").Code; c == 200 {
			t.Error(x, c)
		}
	}
	var tv struct{ URL string }
	s.must("alice", "POST", "/api/videos/"+id+"/tv", "", 200, &tv)
	if c := s.as("", false, "GET", tv.URL, "").Code; c != 200 {
		t.Error("the TV gets", c)
	}
	if c := s.as("", false, "GET", "/s/tv/nothing/video.mp4", "").Code; c != 404 {
		t.Error("a made-up pass gets", c)
	}
	if c := s.as("", false, "POST", "/api/videos/"+id+"/tv", "").Code; c != 401 {
		t.Error("a guest gets", c)
	}
	s.must("alice", "POST", "/api/videos/"+id+"/trash", "", 200, nil)
	if c := s.as("", false, "GET", tv.URL, "").Code; c != 404 {
		t.Error("deleted, but the TV gets", c)
	}
}

func TestHighlights(t *testing.T) {
	t.Parallel()
	s, end := open(t, t.TempDir())
	defer end()
	a := s.upload("alice", "a.mp4", h264(t, "8", "-r", "5"), "")
	b := s.upload("bob", "b.mp4", clipOf(t, "c.mp4", "-t", "6", "-an", "-s", "240x426", "-c:v", "libx264", "-pix_fmt", "yuv420p"), "") // upright, no sound
	s.until(a, settled)
	s.until(b, settled)
	s.sees("alice")
	s.sees("carol")
	clips := `"clips":[{"video":"` + a + `","from":1,"to":3.5},{"video":"` + b + `","from":2,"to":4},{"video":"` + a + `","from":5,"to":6}]`
	s.must("alice", "POST", "/api/highlights", `{"title":"",`+clips+`}`, 400, nil)
	s.must("alice", "POST", "/api/highlights", `{"title":"x","clips":[{"video":"`+a+`","from":3,"to":3.1}]}`, 400, nil)
	var v Video
	s.must("alice", "POST", "/api/highlights", `{"title":"Best of",`+clips+`}`, 201, &v)
	v = s.until(v.ID, settled)
	if v.Status != Ready || math.Abs(v.Result.Duration-5.5) > 0.15 || v.Result.Width != 1280 || v.Result.Height != 720 || v.Result.Audio != "AAC" || v.Source != nil {
		t.Fatalf("%+v %+v", v, v.Result)
	}
	if left, _ := filepath.Glob(filepath.Join(s.lib.dir, "videos", v.ID, "converting*")); len(left) > 0 {
		t.Error("left behind", left)
	}
	for _, x := range s.sees("carol").Videos {
		if x.Clips != nil {
			t.Error("others are told which videos it's from")
		}
	}
	// It can be trimmed like any video.
	s.must("alice", "POST", "/api/videos/"+v.ID+"/trim", `{"from":1,"to":3}`, 200, nil)
	if v = s.until(v.ID, func(v Video) bool { return settled(v) && v.Trimmed != nil }); math.Abs(v.Result.Duration-2) > 0.2 {
		t.Errorf("%+v", v.Result)
	}
	// Someone else's video that isn't for everyone can't be passed on.
	s.must("bob", "PATCH", "/api/videos/"+b, `{"only":["alice"]}`, 200, nil)
	s.must("alice", "POST", "/api/highlights", `{"title":"Best of",`+clips+`}`, 403, nil)
	s.must("carol", "POST", "/api/highlights", `{"title":"Best of",`+clips+`}`, 400, nil)
}

func TestTogether(t *testing.T) {
	t.Parallel()
	s, end := open(t, t.TempDir())
	defer end()
	id := s.upload("alice", "a.mp4", h264(t, "30", "-r", "5"), "")
	s.until(id, settled)
	s.sees("bob")
	s.sees("carol")
	s.must("alice", "PATCH", "/api/videos/"+id, `{"only":["bob"]}`, 200, nil)
	var r struct{ ID string }
	s.must("carol", "POST", "/api/videos/"+id+"/together", `{}`, 404, nil)
	s.must("alice", "POST", "/api/videos/"+id+"/together", `{"at":5}`, 201, &r)
	srv := httptest.NewServer(s.h)
	defer srv.Close()
	enter := func(who string) (func(kind string) string, func()) {
		ctx, stop := context.WithCancel(context.Background())
		q, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/rooms/"+r.ID+"/events", nil)
		q.Header.Set("Remote-User", who)
		q.Header.Set("Remote-Name", strings.ToUpper(who))
		res, err := http.DefaultClient.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 200 {
			stop()
			return nil, nil
		}
		in := bufio.NewScanner(res.Body)
		return func(kind string) string {
			on := false
			for in.Scan() {
				if in.Text() == "event: "+kind {
					on = true
				} else if on && strings.HasPrefix(in.Text(), "data: ") {
					return in.Text()[6:]
				}
			}
			t.Errorf("%s was never told %s", who, kind)
			return ""
		}, func() { stop(); res.Body.Close() }
	}
	if hear, _ := enter("carol"); hear != nil {
		t.Error("someone who may not see the video is in")
	}
	alice, leaveA := enter("alice")
	if x := alice("hello"); !strings.Contains(x, `"at":5`) {
		t.Error(x)
	}
	bob, leaveB := enter("bob")
	bob("hello")
	alice("people")
	if x := alice("people"); x != `["ALICE","BOB"]` {
		t.Error(x)
	}
	s.must("carol", "POST", "/api/rooms/"+r.ID+"/state", `{"playing":true}`, 404, nil)
	s.must("carol", "POST", "/api/rooms/"+r.ID+"/say", `{"text":"x"}`, 404, nil)
	s.must("bob", "POST", "/api/rooms/"+r.ID+"/state", `{"playing":true,"at":10,"speed":1,"page":"p","n":3}`, 204, nil)
	var st roomState
	if err := json.Unmarshal([]byte(alice("state")), &st); err != nil || !st.Playing || st.At != 10 || st.N != 3 || st.Page != "p" {
		t.Errorf("%+v", st)
	}
	s.must("bob", "POST", "/api/rooms/"+r.ID+"/state", `{"playing":true,"at":2,"speed":1,"page":"p","n":2}`, 204, nil) // an older one, late
	s.must("alice", "POST", "/api/rooms/"+r.ID+"/say", `{"text":"<b>hi</b>"}`, 204, nil)
	if x := bob("say"); !strings.Contains(x, "hi") {
		t.Error(x)
	}
	leaveB()
	if x := alice("people"); x != `["ALICE"]` {
		t.Error(x)
	}
	time.Sleep(300 * time.Millisecond)
	bob, leaveB = enter("bob") // later on: where it is by now, and what was said
	var h struct {
		State roomState
		Talk  []line
	}
	if err := json.Unmarshal([]byte(bob("hello")), &h); err != nil || h.State.At < 10.3 || len(h.Talk) != 1 {
		t.Errorf("%+v", h)
	}
	if n := bytes.Count(s.as("bob", false, "GET", "/api/all", "").Body.Bytes(), []byte(r.ID)); n == 0 {
		t.Error("it isn't offered to others")
	}
	if bytes.Contains(s.as("carol", false, "GET", "/api/all", "").Body.Bytes(), []byte(r.ID)) {
		t.Error("carol is told about it")
	}
	leaveA()
	leaveB()
}
