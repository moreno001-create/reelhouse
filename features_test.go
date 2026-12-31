package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func h264(t *testing.T, seconds string, more ...string) []byte {
	return clipOf(t, "c.mp4", append([]string{"-t", seconds, "-c:v", "libx264", "-pix_fmt", "yuv420p"}, more...)...)
}

func (s *site) must(who, method, path, body string, want int, out any) {
	s.t.Helper()
	w := s.as(strings.TrimSuffix(who, ":admins"), false, method, path, body)
	if strings.HasSuffix(who, ":admins") {
		w2 := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Remote-User", strings.TrimSuffix(who, ":admins"))
		r.Header.Set("Remote-Groups", "admins")
		r.Header.Set("X-Reelhouse", "1")
		if w.Code == want && method != "GET" {
			s.t.Fatalf("%s %s: it works without being an admin", method, path)
		}
		s.h.ServeHTTP(w2, r)
		w = w2
	}
	if w.Code != want {
		s.t.Fatalf("%s %s %s: %d %s, not %d", who, method, path, w.Code, w.Body, want)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			s.t.Fatal(err)
		}
	}
}

type everything struct {
	Videos []Video
	Albums []Album
	Places map[string]Place
	People []map[string]string
}

func (s *site) sees(who string) everything {
	s.t.Helper()
	var e everything
	if err := json.Unmarshal(s.as(who, who == "", "GET", "/api/all", "").Body.Bytes(), &e); err != nil {
		s.t.Fatal(err)
	}
	return e
}

func TestPlacesPeopleAndComments(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, end := open(t, dir)
	id := s.upload("alice", "a.mp4", h264(t, "40", "-r", "5"), "")
	s.until(id, settled)
	for _, who := range []string{"alice", "bob", "carol"} {
		s.sees(who)
	}
	s.must("bob", "PUT", "/api/videos/"+id+"/place", `{"at":12.5}`, 204, nil)
	s.must("alice", "PUT", "/api/videos/"+id+"/place", `{"at":39.5}`, 204, nil)
	s.must("bob", "PUT", "/api/videos/nothinghere1/place", `{"at":1}`, 404, nil)
	if w := s.as("", true, "PUT", "/api/videos/"+id+"/place", `{"at":1}`); w.Code != 401 {
		t.Error("a guest keeps a place", w.Code)
	}
	if e := s.sees("bob"); e.Places[id].At != 12.5 || e.Places[id].Done || len(e.People) != 3 {
		t.Errorf("%+v", e)
	}
	if e := s.sees("alice"); !e.Places[id].Done {
		t.Errorf("%+v", e.Places)
	}

	// For chosen people only: gone for the others, in every way; admins and the owner keep it.
	s.must("alice", "PATCH", "/api/videos/"+id, `{"only":["nobody"]}`, 400, nil)
	s.must("alice", "PATCH", "/api/videos/"+id, `{"only":["bob","nobody"]}`, 200, nil)
	if len(s.sees("bob").Videos) != 1 || len(s.sees("carol").Videos) != 0 || len(s.sees("").Videos) != 0 || len(s.sees("alice").Videos) != 1 {
		t.Error("chosen people")
	}
	for _, p := range []string{"/media/" + id + "/video.mp4", "/media/" + id + "/picture.jpg", "/media/" + id + "/preview.jpg", "/media/" + id + "/subtitles.vtt"} {
		s.must("carol", "GET", p, "", 404, nil)
	}
	for _, x := range [][3]string{{"PATCH", "", `{"title":"x"}`}, {"POST", "/comments", `{"text":"x"}`}, {"POST", "/heart", ""}, {"POST", "/trim", `{"from":1,"to":3}`}, {"PUT", "/place", `{"at":3}`}} {
		s.must("carol", x[0], "/api/videos/"+id+x[1], x[2], 404, nil)
	}

	// Comments and hearts.
	var v Video
	s.must("bob", "POST", "/api/videos/"+id+"/comments", `{"text":"  "}`, 400, nil)
	s.must("bob", "POST", "/api/videos/"+id+"/comments", `{"text":"<b>Lovely</b>"}`, 200, &v)
	s.must("alice", "POST", "/api/videos/"+id+"/comments", `{"text":"Thanks"}`, 200, &v)
	s.must("bob", "DELETE", "/api/videos/"+id+"/comments/"+v.Comments[1].ID, "", 403, nil)
	s.must("alice", "DELETE", "/api/videos/"+id+"/comments/"+v.Comments[0].ID, "", 200, &v)
	s.must("bob", "POST", "/api/videos/"+id+"/heart", "", 200, nil)
	s.must("bob", "POST", "/api/videos/"+id+"/heart", "", 200, &v)
	if len(v.Comments) != 1 || len(v.Hearts) != 1 {
		t.Errorf("%+v %+v", v.Comments, v.Hearts)
	}
	s.must("alice", "PATCH", "/api/videos/"+id, `{"only":[]}`, 200, nil)
	if w := s.as("", true, "GET", "/api/all", "").Body.String(); strings.Contains(w, "Thanks") || strings.Contains(w, "bob") {
		t.Error("guests are told", w)
	}
	end()
	s, end = open(t, dir) // all of it is kept
	defer end()
	if e := s.sees("bob"); e.Places[id].At != 12.5 || len(e.Videos[0].Comments) != 1 {
		t.Errorf("%+v", e)
	}
	s.must("bob", "DELETE", "/api/videos/"+id+"/place", "", 204, nil)
	if len(s.sees("bob").Places) != 0 {
		t.Error("the place is still there")
	}
}

func TestAlbumsAndTheirLinks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, end := open(t, dir)
	b := h264(t, "2")
	one, two, bobs, secret := s.upload("alice", "one.mp4", b, ""), s.upload("alice", "two.mp4", b, `,"private":true`), s.upload("bob", "bobs.mp4", b, ""), s.upload("bob", "secret.mp4", b, "")
	for _, id := range []string{one, two, bobs, secret} {
		s.until(id, settled)
	}
	for _, who := range []string{"alice", "bob", "carol", "dave"} {
		s.sees(who)
	}
	s.must("bob", "PATCH", "/api/videos/"+secret, `{"only":["dave"]}`, 200, nil)
	var a Album
	s.must("alice", "POST", "/api/albums", `{"title":" "}`, 400, nil)
	s.must("alice", "POST", "/api/albums", `{"title":"Summer","videos":["`+one+`","`+two+`","`+secret+`"]}`, 201, &a)
	if len(a.Videos) != 2 {
		t.Errorf("a video that isn't for alice got in: %v", a.Videos)
	}
	at := "/api/albums/" + a.ID
	s.must("bob", "POST", at+"/videos", `{"videos":["`+bobs+`"]}`, 403, nil)
	s.must("bob", "PATCH", at, `{"open":true}`, 403, nil)
	s.must("alice", "PATCH", at, `{"open":true}`, 200, nil)
	s.must("bob", "POST", at+"/videos", `{"videos":["`+bobs+`","`+secret+`","`+bobs+`"]}`, 200, &a)
	if len(a.Videos) != 4 {
		t.Error(a.Videos)
	}
	see := func(who string, want ...string) {
		t.Helper()
		e := s.sees(who)
		if len(want) == 0 && len(e.Albums) == 0 {
			return
		}
		if len(e.Albums) != 1 || strings.Join(e.Albums[0].Videos, " ") != strings.Join(want, " ") {
			t.Errorf("%s sees %+v, not %v", who, e.Albums, want)
		}
	}
	see("alice", one, two, bobs)
	see("dave", one, two, bobs, secret)
	see("", one, bobs)
	s.must("alice", "PATCH", at, `{"videos":["`+bobs+`","`+two+`","`+one+`"]}`, 200, nil)
	see("dave", bobs, two, one, secret)

	// The link of alice's album: her videos, also the private one, but not bob's. An admin's link has bob's too, unless
	// it's for chosen people.
	links := func(sh *Share) string {
		var i struct{ Videos []Video }
		_ = json.Unmarshal(s.as("", false, "GET", "/s/"+sh.Token+"/info", "").Body.Bytes(), &i)
		var ids []string
		for _, v := range i.Videos {
			ids = append(ids, v.ID)
		}
		return strings.Join(ids, " ")
	}
	s.must("bob", "POST", at+"/share", "", 403, nil)
	s.must("alice", "POST", at+"/share", "", 200, &a)
	if got := links(a.Share); got != two+" "+one {
		t.Errorf("alice's link opens %s", got)
	}
	if e := s.sees("bob"); e.Albums[0].Share != nil {
		t.Error("bob is told the link")
	}
	s.must("alice", "GET", "/s/"+a.Share.Token+"/"+two+"/video.mp4", "", 200, nil)
	s.must("alice", "GET", "/s/"+a.Share.Token+"/"+bobs+"/video.mp4", "", 404, nil)
	s.must("alice", "DELETE", at+"/share", "", 200, nil)
	s.must("root:admins", "POST", at+"/share", "", 200, &a)
	if got := links(a.Share); got != bobs+" "+one {
		t.Errorf("an admin's link opens %s", got)
	}

	// Out of it: bob takes his own out, not alice's. In the trash it's hidden, deleted for good it's gone.
	s.must("bob", "DELETE", at+"/videos/"+one, "", 403, nil)
	s.must("bob", "DELETE", at+"/videos/"+bobs, "", 200, nil)
	s.must("alice", "POST", "/api/videos/"+one+"/trash", "", 200, nil)
	see("alice", two)
	s.must("alice", "DELETE", "/api/videos/"+one, "", 204, nil)
	end()
	s, end = open(t, dir)
	defer end()
	see("dave", two, secret)
	s.must("bob", "DELETE", at, "", 403, nil)
	s.must("alice", "DELETE", at, "", 204, nil)
	see("alice")
	// Uploading into an album.
	s.must("alice", "POST", "/api/albums", `{"title":"New"}`, 201, &a)
	if len(s.sees("bob").Albums) != 0 {
		t.Error("an empty album shows")
	}
	in, not := s.upload("alice", "in.mp4", b, `,"album":"`+a.ID+`"`), s.upload("bob", "not.mp4", b, `,"album":"`+a.ID+`"`)
	s.until(in, settled)
	s.until(not, settled)
	if v := s.sees("alice").Albums[0].Videos; len(v) != 1 || v[0] != in {
		t.Error(v)
	}
}

func TestLinksThatEndOrAskAPassword(t *testing.T) {
	t.Parallel()
	s, end := open(t, t.TempDir())
	defer end()
	id := s.upload("alice", "a.mp4", h264(t, "2"), "")
	s.until(id, settled)
	at := "/api/videos/" + id + "/share"
	var v Video
	s.must("alice", "POST", at, `{"ends":"2001-01-01T00:00:00Z"}`, 400, nil)
	s.must("alice", "POST", at, `{"password":"abc"}`, 400, nil)
	s.must("alice", "POST", at, `{"password":"sesame"}`, 200, &v)
	link := "/s/" + v.Share.Token
	if !v.Share.Locked || v.Share.Hash != "" || strings.Contains(s.as("alice", false, "GET", "/api/all", "").Body.String(), `"hash"`) {
		t.Errorf("%+v", v.Share)
	}
	ask := func(cookie *http.Cookie, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, link+path, strings.NewReader(body))
		r.Header.Set("X-Reelhouse", "1")
		r.Header.Set("X-Forwarded-Proto", "https")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		s.h.ServeHTTP(w, r)
		return w
	}
	files := []string{"/info", "/" + id + "/video.mp4", "/" + id + "/picture.jpg"}
	for _, f := range files {
		if w := ask(nil, "GET", f, ""); w.Code != 401 {
			t.Errorf("%s without the password: %d", f, w.Code)
		}
	}
	w := ask(nil, "POST", "/open", `{"password":"sesame"}`)
	c := w.Result().Cookies()
	if w.Code != 204 || len(c) != 1 || !c[0].HttpOnly || !c[0].Secure || c[0].Path != link {
		t.Fatalf("%d %+v", w.Code, c)
	}
	for _, f := range files {
		if w := ask(c[0], "GET", f, ""); w.Code != 200 {
			t.Errorf("%s with it: %d", f, w.Code)
		}
	}
	_ = ask(c[0], "POST", "/played", "")
	if w := ask(nil, "POST", "/played", ""); w.Code != 401 {
		t.Error("counted without the password", w.Code)
	}
	if x, _ := s.lib.Get(id); x.Share.Plays != 1 {
		t.Error(x.Share.Plays)
	}
	// Guessing is slowed down, also for the right one.
	for range 5 {
		if w := ask(nil, "POST", "/open", `{"password":"wrong"}`); w.Code != 403 {
			t.Fatal(w.Code)
		}
	}
	if w := ask(nil, "POST", "/open", `{"password":"sesame"}`); w.Code != 429 {
		t.Error(w.Code)
	}
	// Another password: who had the first has to give it again. Changing only the end keeps link and password.
	s.must("alice", "POST", at, `{"password":"other one"}`, 200, nil)
	if w := ask(c[0], "GET", "/info", ""); w.Code != 401 {
		t.Error(w.Code)
	}
	s.must("alice", "POST", at, `{"ends":"`+time.Now().Add(700*time.Millisecond).Format(time.RFC3339Nano)+`"}`, 200, &v)
	if "/s/"+v.Share.Token != link || !v.Share.Locked {
		t.Errorf("%+v", v.Share)
	}
	s.must("alice", "POST", at, `{"password":"","ends":"`+time.Now().Add(700*time.Millisecond).Format(time.RFC3339Nano)+`"}`, 200, &v)
	if w := ask(nil, "GET", "/info", ""); w.Code != 200 {
		t.Error(w.Code)
	}
	time.Sleep(800 * time.Millisecond)
	for _, f := range files {
		if w := ask(nil, "GET", f, ""); w.Code != 404 {
			t.Errorf("%s after its end: %d", f, w.Code)
		}
	}
}

func TestTrim(t *testing.T) {
	t.Parallel()
	s, end := open(t, t.TempDir())
	defer end()
	id := s.upload("alice", "holiday.mov", h264(t, "20", "-r", "10"), "")
	whole := s.until(id, func(v Video) bool { return settled(v) && v.Preview != nil })
	if whole.HasSource || whole.Preview.Count != 20 || whole.Preview.Width != 160 {
		t.Fatalf("%+v %+v", whole, whole.Preview)
	}
	at := "/api/videos/" + id
	s.must("alice", "PUT", at+"/subtitles", `{"text":"1\n00:00:01,000 --> 00:00:02,000\nToo early\n\n2\n00:00:06,000 --> 00:00:08,500\n<i>Hello</i> & welcome\nall\n"}`, 200, nil)
	s.must("bob", "POST", at+"/trim", `{"from":1,"to":3}`, 403, nil)
	for _, bad := range []string{`{"from":3,"to":3.5}`, `{"from":-1,"to":5}`, `{"from":0,"to":99}`, `{"from":0,"to":0}`} {
		s.must("alice", "POST", at+"/trim", bad, 400, nil)
	}
	trimmed := func(from, to float64) Video {
		t.Helper()
		v := s.until(id, func(v Video) bool {
			return settled(v) && v.Trimmed != nil && v.Trimmed.From == from && v.Preview != nil && v.Preview.Of == v.Made
		})
		if v.Error != "" || !v.HasSource || v.Trimmed.To != to || v.Result.Duration < to-from-0.2 || v.Result.Duration > to-from+0.2 || v.Source.Duration < 19.5 {
			t.Fatalf("%+v %+v %+v", v, v.Trimmed, v.Result)
		}
		return v
	}
	s.must("alice", "POST", at+"/trim", `{"from":5,"to":15}`, 200, nil)
	trimmed(5, 15)
	b, _ := os.ReadFile(s.lib.path(id, "subtitles.vtt"))
	if !strings.Contains(string(b), "00:00:01.000 --> 00:00:03.500\nHello &amp; welcome\nall") || strings.Contains(string(b), "early") {
		t.Errorf("%s", b)
	}
	s.must("alice", "POST", at+"/trim", `{"from":2,"to":6}`, 200, nil) // of what's left
	trimmed(7, 11)
	// The whole again, as it was: not converted, and nothing kept twice.
	s.must("alice", "POST", at+"/trim", `{"from":0,"to":0}`, 200, nil)
	v := s.until(id, func(v Video) bool { return settled(v) && v.Trimmed == nil })
	if v.HasSource || v.Result.Duration < 19.5 || v.Plan.Mode != "copy" || v.Result.Size < whole.Result.Size*9/10 {
		t.Errorf("%+v %+v", v, v.Result)
	}
	// Trimmed, and the whole deleted to free its room: it can't be undone, and is trimmed from what there is.
	s.must("alice", "POST", at+"/trim", `{"from":5,"to":15}`, 200, nil)
	trimmed(5, 15)
	s.must("alice", "DELETE", at+"/source", "", 200, nil)
	s.must("alice", "POST", at+"/trim", `{"from":0,"to":0}`, 400, nil)
	s.must("alice", "POST", at+"/trim", `{"from":0,"to":4}`, 200, nil)
	v = s.until(id, func(v Video) bool { return settled(v) && v.Trimmed != nil })
	if v.Result.Duration > 4.2 || v.Source.Duration > 10.2 {
		t.Errorf("%+v %+v", v.Source, v.Result)
	}
}

func TestImport(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, end := open(t, dir)
	defer end()
	b := h264(t, "2")
	old := time.Now().Add(-time.Hour)
	put := func(name string, when time.Time) {
		f := filepath.Join(dir, "import", name)
		_ = os.MkdirAll(filepath.Dir(f), 0o750)
		if err := os.WriteFile(f, b, 0o640); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(f, when, when)
	}
	put("one.mp4", old)
	put("Garden 2019/two.MP4", old)
	put("Garden 2019/three_b.mp4", old)
	put("copying.mp4", time.Now())
	put("notes.txt", old)
	put(".hidden/x.mp4", old)
	_ = os.WriteFile(filepath.Join(dir, "outside.mp4"), b, 0o640)
	_ = os.Symlink(filepath.Join(dir, "outside.mp4"), filepath.Join(dir, "import", "link.mp4"))
	s.must("alice", "GET", "/api/import", "", 403, nil)
	var l struct{ Files []waitingFile }
	s.must("root:admins", "GET", "/api/import", "", 200, &l)
	if len(l.Files) != 4 {
		t.Fatalf("%+v", l.Files)
	}
	var r struct{ Added int }
	s.must("root:admins", "POST", "/api/import", `{"files":["one.mp4","Garden 2019/two.MP4","Garden 2019/three_b.mp4","copying.mp4","../outside.mp4","link.mp4"],"albums":true}`, 200, &r)
	if r.Added != 3 {
		t.Fatal(r.Added)
	}
	for _, v := range s.lib.List() {
		if v := s.until(v.ID, settled); v.Status != Ready || v.Owner != "root" {
			t.Errorf("%+v", v)
		}
	}
	e := s.sees("alice")
	if len(e.Videos) != 3 || len(e.Albums) != 1 || e.Albums[0].Title != "Garden 2019" || len(e.Albums[0].Videos) != 2 {
		t.Errorf("%+v", e.Albums)
	}
	if _, err := os.Stat(filepath.Join(dir, "import", "Garden 2019")); err == nil {
		t.Error("the empty folder is still there")
	}
	for _, f := range []string{"outside.mp4", "import/copying.mp4", "import/notes.txt"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Error(err)
		}
	}
}

func TestSubtitlesAndSearch(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// A stand-in for whisper-cli, which writes what the real one does.
	fake := filepath.Join(t.TempDir(), "whisper-cli")
	script := `#!/bin/sh
echo "$@" >> ` + dir + `/asked
while [ $# -gt 0 ]; do [ "$1" = -of ] && out="$2"; [ "$1" = -f ] && wav="$2"; shift; done
test -s "$wav" || exit 3
echo "whisper_print_progress_callback: progress =  50%" >&2
cat > "$out.json" <<'J'
{"result":{"language":"nl"},"transcription":[
{"offsets":{"from":0,"to":1000},"text":" [Muziek]"},{"offsets":{"from":1000,"to":2000},"text":" Kijk de zee <3"},{"offsets":{"from":2000,"to":3000},"text":" is prachtig vandaag"},
{"offsets":{"from":3000,"to":4000},"text":" Bedankt"},{"offsets":{"from":4000,"to":5000},"text":" Bedankt"},{"offsets":{"from":5000,"to":6000},"text":" ♪"}]}
J
`
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(dir, "models"), 0o750)
	_ = os.WriteFile(filepath.Join(dir, "models", speechModel.name), nil, 0o640)
	s, end := open(t, dir)
	defer end()
	s.lib.mu.Lock()
	s.lib.whisper, s.lib.autoSubs = fake, true
	s.lib.mu.Unlock()
	done := func(v Video) bool {
		return settled(v) && v.Subs != nil && v.Subs.Status != Queued && v.Subs.Status != Making
	}
	b := h264(t, "8", "-r", "5")
	id, quiet := s.upload("alice", "zee.mp4", b, ""), s.upload("alice", "quiet.mp4", clipOf(t, "q.mp4", "-t", "2", "-an", "-c:v", "libx264", "-pix_fmt", "yuv420p"), "")
	v := s.until(id, done)
	if v.Subs.Status != Ready || v.Subs.Lang != "nl" {
		t.Fatalf("%+v", v.Subs)
	}
	if v := s.until(quiet, done); v.Subs.Status != None {
		t.Errorf("%+v", v.Subs)
	}
	text := s.as("bob", false, "GET", "/media/"+id+"/subtitles.vtt", "").Body.String()
	if text != "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nKijk de zee &lt;3\n\n00:00:02.000 --> 00:00:03.000\nis prachtig vandaag\n\n00:00:03.000 --> 00:00:05.000\nBedankt\n" {
		t.Errorf("%q", text)
	}
	find := func(who, q string) string {
		return strings.TrimSpace(s.as(who, who == "", "GET", "/api/search?q="+q, "").Body.String())
	}
	for q, want := range map[string]string{"zee": `"at":1,"text":"Kijk de zee`, "zee+vandaag": `"at":1,"text":"Kijk de zee \u003c3 is prachtig vandaag"`, "VANDAAG": `"at":2`} {
		if got := find("bob", q); !strings.Contains(got, want) {
			t.Errorf("%s: %s", q, got)
		}
	}
	if got := find("bob", "sneeuw"); got != "[]" {
		t.Error(got)
	}
	s.must("alice", "PATCH", "/api/videos/"+id, `{"private":true}`, 200, nil)
	if got := find("", "zee"); got != "[]" {
		t.Error("a guest finds a private video", got)
	}
	// In a language someone chose; then someone's own file, which stays; then none.
	s.must("alice", "POST", "/api/videos/"+id+"/subtitles", `{"lang":"--help"}`, 400, nil)
	s.must("alice", "POST", "/api/videos/"+id+"/subtitles", `{"lang":"fy"}`, 200, nil)
	s.until(id, done)
	if b, _ := os.ReadFile(filepath.Join(dir, "asked")); !strings.Contains(string(b), "-l fy") {
		t.Errorf("%s", b)
	}
	s.must("alice", "PUT", "/api/videos/"+id+"/subtitles", `{"text":"nothing"}`, 400, nil)
	s.must("alice", "PUT", "/api/videos/"+id+"/subtitles", `{"text":"WEBVTT\n\n00:01.000 --> 00:02.000\nMine\n"}`, 200, nil)
	if got := find("bob", "mine"); !strings.Contains(got, id) || find("bob", "zee") != "[]" {
		t.Error(got)
	}
	s.must("alice", "DELETE", "/api/videos/"+id+"/subtitles", "", 200, nil)
	s.must("bob", "GET", "/media/"+id+"/subtitles.vtt", "", 404, nil)
	time.Sleep(300 * time.Millisecond)
	if v, _ := s.lib.Get(id); v.Subs.Status != None {
		t.Errorf("they came back by themselves: %+v", v.Subs)
	}
}

func TestOneSize(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, end := open(t, dir)
	const boss = "boss:admins"
	b := clipOf(t, "a.mp4", "-t", "3", "-vf", "scale=1280:720", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac")
	add := func(more string) string { return s.upload("alice", "a.mp4", b, more) }
	copies := func(id string, want bool) {
		t.Helper()
		v := s.until(id, streamed)
		made, _ := filepath.Glob(filepath.Join(dir, "videos", id, "hls*"))
		if want != (v.Streams.Status == Ready) || want != (len(made) > 0) || want == v.One {
			t.Errorf("copies %v, wanted %v: %+v %v", v.Streams, want, v.One, made)
		}
	}
	plain, single := add(""), add(`,"one":true`)
	copies(plain, true)
	copies(single, false)

	s.must("alice", "PUT", "/api/sizes", `{"one":true}`, 403, nil)
	s.must(boss, "PUT", "/api/sizes", `{}`, 400, nil)
	s.must(boss, "PUT", "/api/sizes", `{"one":true}`, 204, nil)
	copies(plain, true) // what's there stays
	copies(add(""), false)
	copies(add(`,"one":false`), true)

	// It's kept when the video is made again, until someone asks for the copies.
	s.must("alice", "POST", "/api/videos/"+single+"/trim", `{"from":0,"to":2}`, 200, nil)
	s.until(single, func(v Video) bool { return streamed(v) && v.Trimmed != nil })
	copies(single, false)
	s.must("alice", "POST", "/api/videos/"+single+"/streams", ``, 200, nil)
	copies(single, true)
	s.must("alice", "DELETE", "/api/videos/"+single+"/streams", ``, 200, nil)
	copies(single, false)

	end()
	s, end = open(t, dir)
	defer end()
	copies(single, false)
	var all struct{ One bool }
	s.must("alice", "GET", "/api/all", "", 200, &all)
	if !all.One {
		t.Error("the choice wasn't kept")
	}
}
