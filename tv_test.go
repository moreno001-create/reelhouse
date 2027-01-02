package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// tv asks as a TV with its key, which Homeport lets through without an account.
func (s *site) tv(key, method, path, body string) *httptest.ResponseRecorder {
	s.t.Helper()
	r := httptest.NewRequest(method, "/open/tv"+path, strings.NewReader(body))
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, r)
	return w
}

// connects lets a TV in with who's account.
func (s *site) connects(who string) (key string, t TV) {
	s.t.Helper()
	var a struct{ Code, Secret, Key string }
	_ = json.Unmarshal(s.tv("", "POST", "/ask", `{"name":"Living room"}`).Body.Bytes(), &a)
	if w := s.tv("", "POST", "/wait", fmt.Sprintf(`{"secret":%q}`, a.Secret)); w.Code != 202 {
		s.t.Fatal("waiting", w.Code, w.Body)
	}
	s.must(who, "POST", "/api/tvs", fmt.Sprintf(`{"code":%q}`, strings.ToLower(a.Code[:3]+" "+a.Code[3:])), 200, &t)
	_ = json.Unmarshal(s.tv("", "POST", "/wait", fmt.Sprintf(`{"secret":%q}`, a.Secret)).Body.Bytes(), &a)
	if a.Key == "" {
		s.t.Fatal("no key")
	}
	if w := s.tv("", "POST", "/wait", fmt.Sprintf(`{"secret":%q}`, a.Secret)); w.Code != 410 {
		s.t.Error("the key is told twice", w.Code)
	}
	if c := s.do("carol", "POST", "/api/tvs", fmt.Appendf(nil, `{"code":%q}`, a.Code), nil); c != 400 {
		s.t.Error("the code works twice", c)
	}
	return a.Key, t
}

func TestTV(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, end := open(t, dir)
	const boss = "boss:admins"
	s.sees("bob")
	s.sees("carol")
	ids := map[string]string{}
	for i, x := range []string{"", `,"private":true`, `,"only":["bob"]`, ""} {
		name := []string{"all", "accounts", "chosen", "hidden"}[i]
		ids[name] = s.upload(boss, name+".mp4", h264(t, fmt.Sprint(20+i), "-s", "1280x720"), x)
	}
	for _, id := range ids {
		s.until(id, streamed)
	}
	s.must(boss, "PUT", "/api/hidden", `{"password":"open sesame"}`, 204, nil)
	pass := passOf(s.with(boss, "", "POST", "/api/hidden/open", `{"password":"open sesame"}`))
	if c := s.with(boss, pass, "PATCH", "/api/videos/"+ids["hidden"], `{"title":"hidden","hidden":true}`); c.Code != 200 {
		t.Fatal(c.Code, c.Body)
	}

	// Without a key, or with a wrong one: nothing.
	for _, key := range []string{"", "x", strings.Repeat("a", 26)} {
		for _, p := range []string{"/all", "/media/" + ids["all"] + "/video.mp4", "/media/" + ids["all"] + "/picture.jpg"} {
			if w := s.tv(key, "GET", p, ""); w.Code != 401 || strings.Contains(w.Body.String(), "all.mp4") {
				t.Error(key, p, w.Code)
			}
		}
	}
	if w := s.as("", false, "POST", "/api/tvs", `{"code":"ABCDEF"}`); w.Code != 401 {
		t.Error("anyone can let a TV in", w.Code)
	}
	if w := s.as("", true, "GET", "/api/tvs", ""); w.Code != 401 {
		t.Error("anyone sees the TVs", w.Code)
	}

	key, tv := s.connects("alice")
	if tv.Name != "Living room" || tv.By != "alice" || tv.Hash != "" {
		t.Errorf("%+v", tv)
	}
	var all struct {
		Name   string
		Videos []Video
		Places map[string]Place
	}
	get := func() {
		t.Helper()
		all.Videos, all.Places = nil, nil
		w := s.tv(key, "GET", "/all", "")
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &all) != nil {
			t.Fatal(w.Code, w.Body)
		}
	}
	get()
	if len(all.Videos) != 1 || all.Videos[0].ID != ids["all"] || all.Videos[0].Owner != "" {
		t.Errorf("%+v", all.Videos)
	}
	v, _ := s.lib.Get(ids["all"])
	for _, f := range []string{"video.mp4", "picture.jpg", "hls/" + v.Streams.Version + "/master.m3u8", "hls/" + v.Streams.Version + "/0.mp4"} {
		if w := s.tv(key, "GET", "/media/"+v.ID+"/"+f, ""); w.Code != 200 || w.Body.Len() == 0 {
			t.Error(f, w.Code)
		}
	}
	for _, name := range []string{"accounts", "chosen", "hidden"} {
		x, _ := s.lib.Get(ids[name])
		for _, f := range []string{"video.mp4", "picture.jpg", "original.mp4", "subtitles.vtt", "words/en", "hls/" + x.Streams.Version + "/master.m3u8"} {
			if w := s.tv(key, "GET", "/media/"+x.ID+"/"+f, ""); w.Code != 404 {
				t.Error(name, f, w.Code)
			}
		}
		if w := s.tv(key, "POST", "/media/"+x.ID+"/place", `{"at":5}`); w.Code != 404 {
			t.Error(name, "place", w.Code)
		}
	}
	// The key is for these addresses only.
	r := httptest.NewRequest("GET", "/api/all", nil)
	r.Header.Set("Authorization", "Bearer "+key)
	w := httptest.NewRecorder()
	if s.h.ServeHTTP(w, r); w.Code != 401 {
		t.Error("the key opens the site", w.Code)
	}

	// Its place is its own, and counted.
	if w := s.tv(key, "POST", "/media/"+v.ID+"/place", `{"at":12,"watched":11}`); w.Code != 204 {
		t.Fatal(w.Code, w.Body)
	}
	if get(); all.Places[v.ID].At != 12 {
		t.Errorf("%+v", all.Places)
	}
	var st statistics
	s.do(boss, "GET", "/api/statistics?days=7", nil, &st)
	if x := st.of(v.ID); x == nil || x.Views != 1 || x.People != 1 || x.Seconds != 11 {
		t.Errorf("%+v", x)
	}
	if s.lib.people["tv "+tv.ID] != nil {
		t.Error("it's one of the people")
	}
	s.tv(key, "POST", "/media/"+v.ID+"/place", `{"forget":true}`)
	if get(); len(all.Places) != 0 {
		t.Errorf("%+v", all.Places)
	}

	// The key isn't on the disk, and works after a restart.
	if b, _ := os.ReadFile(filepath.Join(dir, "tvs.json")); strings.Contains(string(b), key) || !strings.Contains(string(b), "Living room") {
		t.Error("tvs.json", string(b))
	}
	end()
	s, end = open(t, dir)
	defer end()
	get()

	// Who let it in, and admins, can send it away.
	var tvs []TV
	s.must("alice", "GET", "/api/tvs", "", 200, &tvs)
	if len(tvs) != 1 || tvs[0].Hash != "" {
		t.Errorf("%+v", tvs)
	}
	if s.do("bob", "GET", "/api/tvs", nil, &tvs); len(tvs) != 0 {
		t.Errorf("bob sees %+v", tvs)
	}
	s.can("bob", "DELETE", "/api/tvs/"+tv.ID, "", 404, nil)
	s.must(boss, "DELETE", "/api/tvs/"+tv.ID, "", 204, nil)
	if w := s.tv(key, "GET", "/all", ""); w.Code != 401 {
		t.Error("it's still let in", w.Code)
	}
}

func TestTVAsking(t *testing.T) {
	t.Parallel()
	s, end := open(t, t.TempDir())
	defer end()
	for i := range mostFrom + 1 {
		if w := s.tv("", "POST", "/ask", `{"name":"x"}`); (w.Code == 200) != (i < mostFrom) {
			t.Error(i, w.Code)
		}
	}
	s.lib.mu.Lock()
	for _, a := range s.lib.asking {
		a.until = time.Now().Add(-time.Second)
	}
	var code, secret string
	for k, a := range s.lib.asking {
		code, secret = a.code, k
	}
	s.lib.mu.Unlock()
	s.can("alice", "POST", "/api/tvs", fmt.Sprintf(`{"code":%q}`, code), 400, nil)
	if w := s.tv("", "POST", "/wait", fmt.Sprintf(`{"secret":%q}`, secret)); w.Code != 410 {
		t.Error(w.Code)
	}
	if w := s.tv("", "POST", "/ask", `{"name":"x"}`); w.Code != 200 {
		t.Error("old ones stay", w.Code)
	}
	if len(newCode()) != 6 {
		t.Error("code")
	}
}
