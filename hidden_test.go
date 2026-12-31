package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// with asks as someone whose browser has cookies.
func (s *site) with(who, cookie, method, path, body string) *httptest.ResponseRecorder {
	s.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	name, groups, _ := strings.Cut(who, ":")
	r.Header.Set("Remote-User", name)
	r.Header.Set("Remote-Groups", groups)
	r.Header.Set("X-Reelhouse", "1")
	if cookie != "" {
		r.Header.Set("Cookie", hiddenCookie+"="+cookie)
	}
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, r)
	return w
}

func passOf(w *httptest.ResponseRecorder) string {
	for _, c := range w.Result().Cookies() {
		if c.Name == hiddenCookie {
			return c.Value
		}
	}
	return ""
}

func TestHidden(t *testing.T) {
	s, end := open(t, t.TempDir())
	defer end()
	const boss = "boss:admins"
	for _, who := range []string{boss, "alice", "bob"} {
		s.sees(who)
	}
	id := s.upload("alice", "secret thing.mp4", h264(t, "2"), "")
	other := s.upload("alice", "fine.mp4", h264(t, "3"), "")
	s.until(id, streamed)
	s.until(other, streamed)
	var al Album
	s.must("alice", "POST", "/api/albums", `{"title":"Mine","videos":["`+id+`","`+other+`"]}`, 201, &al)
	var sh Video
	s.must("alice", "POST", "/api/videos/"+id+"/share", ``, 200, &sh)
	var tv struct{ URL string }
	s.must("alice", "POST", "/api/videos/"+id+"/tv", ``, 200, &tv)
	s.must("bob", "POST", "/api/videos/"+id+"/comments", `{"text":"wow"}`, 200, nil)
	s.must("alice", "PUT", "/api/videos/"+id+"/place", `{"at":1}`, 204, nil)

	// Nobody can hide anything before an admin sets it up, and only an admin can.
	s.must("alice", "PATCH", "/api/videos/"+id, `{"hidden":true}`, 403, nil)
	s.must("alice", "PUT", "/api/hidden", `{"password":"open sesame"}`, 404, nil)
	s.must(boss, "PUT", "/api/hidden", `{"password":"abc"}`, 400, nil)
	w := s.with(boss, "", "PUT", "/api/hidden", `{"password":"open sesame","people":["alice"]}`)
	pass := passOf(w)
	if w.Code != 204 || pass == "" {
		t.Fatal(w.Code, w.Body)
	}
	if b, _ := os.ReadFile(filepath.Join(s.lib.dir, "settings.json")); bytes.Contains(b, []byte("sesame")) {
		t.Error("the password itself is kept")
	}

	// A page that's open while it's hidden is told it's gone.
	srv := httptest.NewServer(s.h)
	defer srv.Close()
	listen := func(who, cookie string) (*bufio.Reader, func()) {
		ctx, stop := context.WithCancel(context.Background())
		r, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/events", nil)
		r.Header.Set("Remote-User", who)
		r.Header.Set("Cookie", hiddenCookie+"="+cookie)
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		b := bufio.NewReader(res.Body)
		_, _ = b.ReadString('{')
		return b, stop
	}
	page, stop := listen("bob", "")
	defer stop()
	if w := s.with("alice", "", "PATCH", "/api/videos/"+id, `{"hidden":true}`); w.Code != 200 || strings.Contains(w.Body.String(), "secret") {
		t.Fatal(w.Code, w.Body)
	}
	for {
		l, err := page.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(l, "secret thing") {
			t.Fatal("bob's page is told about it: ", l)
		}
		if strings.Contains(l, `{"id":"`+id) {
			break
		}
	}

	// While it's locked it isn't there, for its owner and an admin too, whatever is asked.
	locked := func(who, cookie string) {
		t.Helper()
		for _, x := range []string{"GET /media/%s/video.mp4", "GET /media/%s/picture.jpg", "GET /media/%s/preview.jpg", "GET /media/%s/source", "GET /media/%s/subtitles.vtt", "GET /media/%s/words/en", "GET /media/%s/small/1.mp4",
			"PATCH /api/videos/%s", "POST /api/videos/%s/tv", "POST /api/videos/%s/together", "POST /api/videos/%s/share", "POST /api/videos/%s/trash", "DELETE /api/videos/%s", "POST /api/videos/%s/heart", "PUT /api/videos/%s/place",
			"POST /api/videos/%s/comments", "PUT /api/videos/%s/chapters", "PUT /api/videos/%s/intro", "POST /api/videos/%s/convert"} {
			method, path, _ := strings.Cut(fmt.Sprintf(x, id), " ")
			body := `{"at":1,"text":"x","hidden":false}`
			if w := s.with(who, cookie, method, path, body); w.Code != 404 && !(strings.HasPrefix(x, "PATCH") && w.Code == 403) {
				t.Errorf("%s: %s gives %d %s", who, x, w.Code, w.Body)
			}
		}
		for _, x := range []string{"/api/all", "/api/space", "/api/search?q=secret"} {
			if w := s.with(who, cookie, "GET", x, ""); strings.Contains(w.Body.String(), id) || strings.Contains(w.Body.String(), "secret") {
				t.Errorf("%s: %s tells of it: %s", who, x, w.Body)
			}
		}
		if w := s.with(who, cookie, "POST", "/api/known", fmt.Sprintf(`{"files":[{"name":"secret thing.mp4","size":%d}]}`, len(h264(t, "2")))); strings.Contains(w.Body.String(), id) {
			t.Error("the check for twins tells of it")
		}
		if w := s.with(who, cookie, "POST", "/api/highlights", `{"title":"x","clips":[{"video":"`+id+`","from":0,"to":1}]}`); w.Code == 201 || strings.Contains(w.Body.String(), "secret") {
			t.Error("a hidden video in highlights")
		}
	}
	locked("alice", "")
	locked("bob", "")
	locked(boss, "")
	locked("alice", pass) // someone else's
	locked("bob", pass)
	locked(boss, "aaaaaaaaaaaaaaaaaaaaaaaaaa")
	for _, p := range []string{"/s/" + sh.Share.Token + "/info", "/s/" + sh.Share.Token + "/" + id + "/video.mp4", tv.URL} {
		if c := s.as("", false, "GET", p, "").Code; c != 404 {
			t.Errorf("%s: %d", p, c)
		}
	}
	if s.lib.albums[al.ID].Videos[0] != other {
		t.Error("it's still in the album")
	}
	if x := s.with("bob", "", "GET", "/api/all", "").Body.String(); strings.Contains(x, `"hidden"`+`:{`) {
		t.Error("bob is told there's a hidden section")
	}
	if x := s.with("alice", "", "GET", "/api/all", "").Body.String(); !strings.Contains(x, `"hidden":{"open":false,"set":true}`) {
		t.Error("alice isn't")
	}

	// The password opens it, for those who may.
	if c := s.with("bob", "", "POST", "/api/hidden/open", `{"password":"open sesame"}`).Code; c != 404 {
		t.Error("bob", c)
	}
	if c := s.with("alice", "", "POST", "/api/hidden/open", `{"password":"wrong"}`).Code; c != 403 {
		t.Error(c)
	}
	hers := passOf(s.with("alice", "", "POST", "/api/hidden/open", `{"password":"open sesame"}`))
	w = s.with("alice", hers, "GET", "/media/"+id+"/video.mp4", "")
	if hers == "" || w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code, w.Header())
	}
	if x := s.with("alice", hers, "GET", "/api/all", "").Body.String(); !strings.Contains(x, "secret thing") {
		t.Error("it isn't there when it's open")
	}
	for path, want := range map[string]int{"/share": 400, "/together": 400} {
		if c := s.with("alice", hers, "POST", "/api/videos/"+id+path, `{}`).Code; c != want {
			t.Errorf("%s: %d", path, c)
		}
	}
	if w := s.with("alice", hers, "POST", "/api/albums/"+al.ID+"/videos", `{"videos":["`+id+`"]}`); strings.Contains(w.Body.String(), id) {
		t.Error("a hidden video in an album")
	}
	// What's made from it is hidden as well, and so is what's uploaded there; nobody gets news of it.
	var film Video
	_ = json.Unmarshal(s.with("alice", hers, "POST", "/api/highlights", `{"title":"Best bits","clips":[{"video":"`+other+`","from":0,"to":1},{"video":"`+id+`","from":0,"to":1}]}`).Body.Bytes(), &film)
	if !film.Hidden {
		t.Errorf("%+v", film)
	}
	s.until(film.ID, settled)
	s.must("alice", "POST", "/api/uploads", `{"name":"x.mp4","size":5,"hidden":true}`, 403, nil)
	if c := s.with("alice", hers, "POST", "/api/uploads", `{"name":"quiet one.mp4","size":5,"hidden":true}`).Code; c != 201 {
		t.Error(c)
	}
	if strings.Contains(s.with("alice", "", "GET", "/api/all", "").Body.String(), "quiet one") {
		t.Error("the unfinished upload shows while it's locked")
	}
	s.lib.mu.Lock()
	s.lib.tellFresh()
	for _, m := range s.lib.people {
		for _, n := range m.News {
			if strings.Contains(n.Text, "secret") || strings.Contains(n.Text, "Best bits") || strings.Contains(n.Link, id) {
				t.Errorf("news for %s: %+v", m.Name, n)
			}
		}
	}
	s.lib.mu.Unlock()

	// A TV address made while it's open stops when it's locked; the page that's open is cut off.
	_ = json.Unmarshal(s.with("alice", hers, "POST", "/api/videos/"+id+"/tv", "").Body.Bytes(), &tv)
	if c := s.as("", false, "GET", tv.URL, "").Code; c != 200 {
		t.Error("tv", c)
	}
	open, stop2 := listen("alice", hers)
	defer stop2()
	s.with("alice", hers, "POST", "/api/hidden/lock", "")
	if _, err := io.ReadAll(open); err != nil {
		t.Error("the page isn't cut off:", err)
	}
	locked("alice", hers)
	if c := s.as("", false, "GET", tv.URL, "").Code; c != 404 {
		t.Error("the TV goes on:", c)
	}

	// Changing the password needs the old one, and locks it everywhere else.
	hers = passOf(s.with("alice", "", "POST", "/api/hidden/open", `{"password":"open sesame"}`))
	if c := s.with(boss, pass, "PUT", "/api/hidden", `{"password":"another one","old":"guess"}`).Code; c != 403 {
		t.Error(c)
	}
	if c := s.with(boss, "", "PUT", "/api/hidden", `{"password":"another one","old":"open sesame"}`).Code; c != 404 { // it has to be open
		t.Error(c)
	}
	if c := s.with(boss, pass, "PUT", "/api/hidden", `{"password":"another one","old":"open sesame"}`).Code; c != 204 {
		t.Error(c)
	}
	locked("alice", hers)
	if c := s.with(boss, pass, "GET", "/media/"+id+"/video.mp4", "").Code; c != 200 {
		t.Error("who changed it is locked out", c)
	}
	// Taken off the list, she can't open it any more.
	if c := s.with(boss, pass, "PUT", "/api/hidden", `{"people":[]}`).Code; c != 204 {
		t.Error(c)
	}
	if c := s.with("alice", "", "POST", "/api/hidden/open", `{"password":"another one"}`).Code; c != 404 {
		t.Error(c)
	}
	// Five wrong ones, and it waits.
	for range 5 {
		s.with(boss, "", "POST", "/api/hidden/open", `{"password":"nope"}`)
	}
	if c := s.with(boss, "", "POST", "/api/hidden/open", `{"password":"another one"}`).Code; c != 429 {
		t.Error("it can be guessed at", c)
	}
	// Out again.
	if w := s.with(boss, pass, "PATCH", "/api/videos/"+id, `{"hidden":false}`); w.Code != 200 {
		t.Error(w.Code, w.Body)
	}
	if !strings.Contains(s.with("bob", "", "GET", "/api/all", "").Body.String(), "secret thing") {
		t.Error("it doesn't come back")
	}
}

func TestHiddenLocksItself(t *testing.T) {
	before := hiddenIdle
	hiddenIdle = 300 * time.Millisecond
	defer func() { hiddenIdle = before }()
	l, err := OpenLibrary(t.TempDir(), 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	l.settings.Hidden = &HiddenLock{People: []string{"a"}}
	x := l.newPass("a")
	for range 4 {
		time.Sleep(150 * time.Millisecond)
		if !l.passWorks(x, "a", true) {
			t.Fatal("it locks while it's used")
		}
	}
	time.Sleep(450 * time.Millisecond)
	l.setMu.Lock()
	n := len(l.passes)
	l.setMu.Unlock()
	if l.passWorks(x, "a", true) || n != 0 {
		t.Error("it stays open")
	}
}

func TestKids(t *testing.T) {
	s, end := open(t, t.TempDir())
	defer end()
	const boss = "boss:admins"
	for _, who := range []string{boss, "kim", "alice"} {
		s.sees(who)
	}
	yes, no := s.upload("alice", "cartoon.mp4", h264(t, "2"), ""), s.upload("alice", "horror.mp4", h264(t, "3"), "")
	s.until(yes, streamed)
	s.until(no, streamed)
	s.must("alice", "PUT", "/api/kids", `{"kids":["kim"]}`, 403, nil)
	s.must(boss, "PUT", "/api/kids", `{"kids":["boss"]}`, 400, nil)
	s.must(boss, "PUT", "/api/kids", `{"kids":["kim"]}`, 204, nil)
	s.must("alice", "PATCH", "/api/videos/"+yes, `{"kids":true}`, 403, nil)
	s.must(boss, "PATCH", "/api/videos/"+yes, `{"kids":true}`, 200, nil)
	if x := s.with("kim", "", "GET", "/api/all", "").Body.String(); strings.Contains(x, "horror") || !strings.Contains(x, "cartoon") || !strings.Contains(x, `"kid":true`) {
		t.Error(x)
	}
	s.must("kim", "GET", "/media/"+no+"/video.mp4", "", 404, nil)
	s.must("kim", "PUT", "/api/hidden", `{"password":"abcdef"}`, 404, nil)
	own := s.upload("kim", "drawing.mp4", h264(t, "2.5"), "")
	s.until(own, streamed)
	s.must("kim", "GET", "/media/"+own+"/picture.jpg", "", 200, nil)
	s.lib.mu.Lock()
	s.lib.fresh = []string{no}
	s.lib.tellFresh()
	if n := s.lib.people["kim"].News; slices.ContainsFunc(n, func(n News) bool { return strings.Contains(n.Text, "horror") }) {
		t.Error(n)
	}
	s.lib.mu.Unlock()
}

func TestReadName(t *testing.T) {
	for name, want := range map[string]string{
		"Garden Tales S01E04 Rose":                          "Garden Tales|1|4|Rose",
		"Space.Walk.TNG.S06E20.The.Chase.1080p.BluRay.x264": "Space Walk TNG|6|20|The Chase",
		"garden_tales_s1e12":                                "garden tales|1|12|",
		"Garden Tales - 2x03 - Mr. Green":                   "Garden Tales|2|3|Mr. Green",
		"Garden Tales (2024) S01 E05":                       "Garden Tales (2024)|1|5|",
		"Holiday 1920x1080":                                 "",
		"S01E02":                                            "",
		"Birthday":                                          "",
		"BOSS01E02":                                         "",
		"Garden.Tales.S01E05.2160p.WEB-DL.DDP5.1.H.265-GROUP": "Garden Tales|1|5|",
	} {
		got := ""
		if e := readName(name); e != nil {
			got = fmt.Sprintf("%s|%d|%d|%s", e.Series, e.Season, e.Number, e.Name)
		}
		if got != want {
			t.Errorf("%s: %q, not %q", name, got, want)
		}
	}
	v := &Video{Title: "Rose", File: "Garden Tales S01E04.mkv"}
	if e := v.episode(); e == nil || e.Name != "Rose" || e.Key != "gardentales" {
		t.Errorf("%+v", e)
	}
	v.Show = &Episode{}
	if v.episode() != nil {
		t.Error("someone said it's in none")
	}
}

// tune is sound that's the same for the same seed: chords that change every so often.
func tune(seed uint64, seconds float64, gain float64) []int16 {
	r := rand.New(rand.NewPCG(seed, 7))
	out := make([]int16, int(seconds*soundRate))
	var f [6]float64
	for i := range out {
		if i%1700 == 0 {
			for k := range f {
				f[k] = 300 + r.Float64()*1700
			}
		}
		x := 0.0
		for _, hz := range f {
			x += math.Sin(2 * math.Pi * hz * float64(i) / soundRate)
		}
		out[i] = int16(x * 900 * gain)
	}
	return out
}

func TestSharedSound(t *testing.T) {
	noise := func(s []int16) []int16 {
		r := rand.New(rand.NewPCG(uint64(len(s)), 1))
		for i := range s {
			s[i] += int16(r.NormFloat64() * 120)
		}
		return s
	}
	a := noise(slices.Concat(tune(1, 21.37, 1), tune(9, 40, 1), tune(2, 90, 1)))
	b := noise(slices.Concat(tune(3, 63.91, 1), tune(9, 40, 0.6), tune(4, 80, 1)))
	began := time.Now()
	x, y, n := sharedSound(soundPrint(a), soundPrint(b))
	if math.Abs(x-21.4) > 0.8 || math.Abs(y-63.9) > 0.8 || math.Abs(n-40) > 1.2 {
		t.Errorf("%.1f %.1f for %.1f", x, y, n)
	}
	if _, _, n := sharedSound(soundPrint(noise(tune(5, 120, 1))), soundPrint(noise(tune(6, 120, 1)))); n > introMin {
		t.Errorf("different sound shares %.1f s", n)
	}
	if _, _, n := sharedSound(soundPrint(make([]int16, 200000)), soundPrint(make([]int16, 200000))); n > 0 {
		t.Errorf("silence shares %.1f s", n)
	}
	t.Logf("took %v", time.Since(began))
}

func TestIntroOfASeason(t *testing.T) {
	s, end := open(t, t.TempDir())
	defer end()
	s.sees("alice")
	dir := t.TempDir()
	episode := func(name string, before float64, seed uint64) string {
		pcm := slices.Concat(tune(seed, before, 1), tune(42, 20, 1), tune(seed+1, 30, 1))
		var b bytes.Buffer
		for _, x := range pcm {
			b.Write([]byte{byte(x), byte(uint16(x) >> 8)})
		}
		raw := filepath.Join(dir, name+".raw")
		_ = os.WriteFile(raw, b.Bytes(), 0o600)
		file := clipOf(t, "e.mp4", "-f", "s16le", "-ar", "5512", "-ac", "1", "-i", raw, "-map", "0:v", "-map", "2:a", "-shortest", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", "-ar", "44100")
		return s.upload("alice", name+".mp4", file, "")
	}
	one, two := episode("Garden Tales S01E01", 5, 100), episode("Garden Tales S01E02", 14, 200)
	for id, from := range map[string]float64{one: 5, two: 14} {
		v := s.until(id, func(v Video) bool { return v.Intro != nil })
		if math.Abs(v.Intro.From-from) > 1 || math.Abs(v.Intro.To-from-20) > 1 {
			t.Errorf("%s: %+v", v.Title, v.Intro)
		}
		if v.Episode == nil || v.Episode.Series != "Garden Tales" {
			t.Errorf("%+v", v.Episode)
		}
	}
	s.must("alice", "PUT", "/api/videos/"+one+"/intro", `{"from":9,"to":3}`, 400, nil)
	s.must("bob", "PUT", "/api/videos/"+one+"/intro", `{"from":0,"to":0}`, 403, nil)
	s.must("alice", "PUT", "/api/videos/"+one+"/intro", `{"from":0,"to":0}`, 200, nil)
	if v, _ := s.lib.Get(one); !v.Intro.Own || v.Intro.To != 0 {
		t.Errorf("%+v", v.Intro)
	}
	s.must("alice", "PATCH", "/api/videos/"+two, `{"show":{"series":"Other Show","season":2,"number":7}}`, 200, nil)
	if v, _ := s.lib.Get(two); v.Episode.Series != "Other Show" || v.Episode.Number != 7 {
		t.Errorf("%+v", v.Episode)
	}
}

func TestTranslate(t *testing.T) {
	bad := 0
	ai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"text-embedding-x"},{"id":"talker"}]}`)
			return
		}
		var in struct {
			Model    string
			Messages []struct{ Content string }
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		var lines []string
		_ = json.Unmarshal([]byte(in.Messages[1].Content), &lines)
		if in.Model != "talker" || !strings.Contains(in.Messages[0].Content, "Spanish") {
			t.Errorf("%+v", in)
		}
		for i := range lines {
			lines[i] = "ES " + lines[i]
		}
		if len(lines) > 8 { // it loses count of long parts
			bad++
			lines = lines[1:]
		}
		b, _ := json.Marshal(lines)
		text, _ := json.Marshal("<think>[hm]</think>Here:\n" + string(b))
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%s}}]}`, text)
	}))
	defer ai.Close()
	s, end := open(t, t.TempDir())
	defer end()
	s.lib.mu.Lock()
	s.lib.ai = newTranslator(ai.URL, "")
	s.lib.mu.Unlock()
	s.sees("alice")
	id := s.upload("alice", "talk.mp4", h264(t, "3"), "")
	s.until(id, streamed)
	s.must("alice", "POST", "/api/videos/"+id+"/subtitles/es", "", 400, nil)
	vtt := "WEBVTT\n"
	for i := range 40 {
		vtt += fmt.Sprintf("\n00:00:00.%03d --> 00:00:00.%03d\nline %d\n", i*20, i*20+10, i)
	}
	b, _ := json.Marshal(map[string]string{"text": vtt})
	s.must("alice", "PUT", "/api/videos/"+id+"/subtitles", string(b), 200, nil)
	s.must("bob", "POST", "/api/videos/"+id+"/subtitles/es", "", 403, nil)
	s.must("alice", "POST", "/api/videos/"+id+"/subtitles/xx", "", 400, nil)
	s.must("alice", "POST", "/api/videos/"+id+"/subtitles/es", "", 200, nil)
	s.until(id, func(v Video) bool { o := v.other("es"); return o != nil && o.Status == Ready })
	w := s.with("bob", "", "GET", "/media/"+id+"/words/es", "")
	if cues := readCues(w.Body.String()); len(cues) != 40 || cues[39].Text != "ES line 39" || cues[1].From != 0.02 || bad == 0 {
		t.Errorf("%d %d %+v", bad, len(cues), cues)
	}
	s.must("bob", "GET", "/media/"+id+"/words/fr", "", 404, nil)
	s.must("bob", "GET", "/media/"+id+"/words/..%2f..%2fsource", "", 404, nil)
	s.must("alice", "DELETE", "/api/videos/"+id+"/subtitles/es", "", 200, nil)
	s.must("bob", "GET", "/media/"+id+"/words/es", "", 404, nil)
	ai.Close()
	s.must("alice", "POST", "/api/videos/"+id+"/subtitles/es", "", 200, nil)
	if v := s.until(id, func(v Video) bool { o := v.other("es"); return o != nil && o.Status == Failed }); !strings.Contains(v.other("es").Error, "local AI") {
		t.Errorf("%+v", v.Subs)
	}
}

func TestVideoChip(t *testing.T) {
	s, end := open(t, t.TempDir())
	defer end()
	s.sees("alice")
	how := make(chan string, 1)
	chip := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var job helperJob
		_ = json.NewDecoder(r.Body).Decode(&job)
		if r.Header.Get("Authorization") != "Bearer key" || !strings.HasPrefix(job.Src, "videos/") || len(job.Outputs) == 0 {
			t.Errorf("%+v", job)
		}
		x := "ok"
		if strings.HasSuffix(job.Src, "source") {
			x = <-how
		}
		if x == "refuse" {
			http.Error(w, "busy", 503)
			return
		}
		fmt.Fprint(w, "out_time_us=1000000\nspeed=9x\nprogress=continue\nprogress=end\n")
		if x == "ok" { // what the chip would do
			for _, o := range job.Outputs {
				args := []string{"-v", "error", "-y", "-i", filepath.Join(s.lib.dir, job.Src), "-vf", fmt.Sprintf("scale=%d:%d", o.Width, o.Height), "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-metadata:s:v", "handler_name=chip", "-g", "9999"}
				keys := "expr:gte(t,n_forced*2)"
				if o.Keys == "source" {
					keys = "source"
				}
				if o.Sound == "" {
					args = append(args, "-an")
				}
				if b, err := exec.Command("ffmpeg", append(args, "-force_key_frames", keys, "-c:a", "aac", filepath.Join(s.lib.dir, o.Dst))...).CombinedOutput(); err != nil {
					t.Error(string(b))
				}
			}
		}
		fmt.Fprintf(w, "result=%s\n", x)
	}))
	defer chip.Close()
	s.lib.mu.Lock()
	s.lib.helper = newHelper(chip.URL, "key")
	s.lib.mu.Unlock()
	file := clipOf(t, "x.mkv", "-t", "9", "-vf", "scale=1280:720", "-c:v", "mpeg4", "-c:a", "ac3")
	for _, x := range []string{"ok", "refuse", "error: no such encoder", "wrong"} {
		how <- x
		v := s.until(s.upload("alice", x+".mkv", file, ""), streamed)
		if v.Status != Ready || v.Result.Video != "H.264" || v.Result.Audio != "AAC" || v.Streams.Status != Ready || len(v.Streams.Qualities) < 2 {
			t.Errorf("%s: %s %+v %+v", x, v.Error, v.Result, v.Streams)
		}
		if left, _ := filepath.Glob(s.lib.path(v.ID, "chip*")); len(left) > 0 {
			t.Error("left behind:", left)
		}
		if by := v.Result.Profile != "High"; by != (x == "ok") { // the stand-in's quick settings don't make High
			t.Errorf("%s: made by the chip: %v (%s)", x, by, v.Result.Profile)
		}
	}
}
