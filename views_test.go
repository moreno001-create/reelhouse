package main

import (
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type statistics struct {
	Since time.Time
	Days  []struct {
		Day string
		Viewed
	}
	Videos []VideoViews
}

func (x statistics) of(id string) *VideoViews {
	for i := range x.Videos {
		if x.Videos[i].ID == id {
			return &x.Videos[i]
		}
	}
	return nil
}

func (x statistics) sum() (all Viewed) {
	for _, d := range x.Days {
		all.add(&d.Viewed)
	}
	return
}

func TestStatistics(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, end := open(t, dir)
	const boss = "boss:admins"
	now := time.Date(2026, 6, 10, 20, 0, 0, 0, time.Local)
	s.lib.mu.Lock()
	s.lib.clock = func() time.Time { return now } // only changed between requests
	s.lib.mu.Unlock()
	go0 := func(d time.Duration) { s.lib.mu.Lock(); now = now.Add(d); s.lib.mu.Unlock() }
	id := s.upload("alice", "film.mp4", h264(t, "60"), "")
	s.until(id, streamed)
	watch := func(who string, at, watched float64) {
		t.Helper()
		go0(time.Duration(watched * float64(time.Second)))
		s.must(who, "PUT", "/api/videos/"+id+"/place", fmt.Sprintf(`{"at":%v,"watched":%v}`, at, watched), 204, nil)
	}
	get := func(days string) (x statistics) {
		t.Helper()
		if c := s.do(boss, "GET", "/api/statistics?days="+days, nil, &x); c != 200 {
			t.Fatal(c)
		}
		return
	}
	check := func(what string, views, finished, people int, seconds float64) {
		t.Helper()
		x := get("30")
		v, all := x.of(id), x.sum()
		if v == nil || v.Views != views || v.Finished != finished || v.People != people || v.Seconds != seconds || all.Views != views || all.Seconds != seconds {
			t.Errorf("%s: %+v, together %+v", what, v, all)
		}
	}
	if v := get("7").of(id); v == nil || v.Before {
		t.Errorf("new: %+v", v)
	}
	watch("alice", 6, 6)
	check("a look isn't a view", 0, 0, 0, 6)
	watch("alice", 12, 6)
	check("ten seconds are", 1, 0, 1, 12)
	watch("alice", 20, 8)
	go0(24 * time.Hour)
	watch("alice", 30, 10)
	check("going on the next day is the same view", 1, 0, 1, 30)
	watch("alice", 60, 30)
	watch("alice", 60, 0)
	check("to the end, once", 1, 1, 1, 60)
	watch("alice", 10, 10)
	check("once more is another view", 2, 1, 1, 70)
	watch("bob", 50, 15)
	check("somebody else", 3, 1, 2, 85)

	// What a page says can't be more than the time that went by.
	s.must("bob", "PUT", "/api/videos/"+id+"/place", `{"at":51,"watched":5000}`, 204, nil)
	check("no more than went by", 3, 1, 2, 90)
	s.must("bob", "PUT", "/api/videos/"+id+"/place", `{"at":51,"watched":-50}`, 204, nil)
	s.must("bob", "PUT", "/api/videos/"+id+"/place", `{"at":51}`, 204, nil)
	check("nor less than nothing", 3, 1, 2, 90)

	// Only admins, and nobody's name.
	for _, who := range []string{"alice", "bob"} {
		s.can(who, "GET", "/api/statistics?days=30", "", 403, nil)
	}
	s.can(boss, "GET", "/api/statistics?days=31", "", 400, nil)
	r := httptest.NewRecorder()
	q := httptest.NewRequest("GET", "/api/statistics?days=30", nil)
	q.Header.Set("Remote-User", "boss")
	q.Header.Set("Remote-Groups", "admins")
	s.h.ServeHTTP(r, q)
	kept, _ := os.ReadFile(filepath.Join(dir, "views.json"))
	for _, b := range []string{r.Body.String(), string(kept)} {
		if strings.Contains(b, "alice") || strings.Contains(b, "bob") || len(b) < 50 {
			t.Error("names:", b)
		}
	}

	// Taking it off one's list doesn't change what was counted; it's still there after a restart.
	s.must("bob", "DELETE", "/api/videos/"+id+"/place", "", 204, nil)
	check("off the list", 3, 1, 2, 90)
	end()
	s, end = open(t, dir)
	defer end()
	s.lib.mu.Lock()
	s.lib.clock = func() time.Time { return now }
	s.lib.mu.Unlock()
	check("after a restart", 3, 1, 2, 90)

	// Weeks later it isn't in the short periods any more.
	go0(8 * 24 * time.Hour)
	if x := get("7"); x.of(id).Views != 0 || x.of(id).People != 0 || !x.of(id).Before || x.sum().Views != 0 || len(x.Days) != 7 {
		t.Errorf("%+v", x.of(id))
	}
	check("but in the longer one", 3, 1, 2, 90)

	// Through a link: counted for the video, and once for the link.
	var v Video
	s.must("alice", "POST", "/api/videos/"+id+"/share", `{}`, 200, &v)
	for _, b := range []string{fmt.Sprintf(`{"video":%q}`, id), fmt.Sprintf(`{"video":%q,"again":true}`, id), `{"video":"notinthelink"}`, ""} {
		if w := s.as("", false, "POST", "/s/"+v.Share.Token+"/played", b); w.Code != 204 {
			t.Error(b, w.Code)
		}
	}
	if x := get("7").of(id); x.Links != 2 || x.Views != 0 {
		t.Errorf("links: %+v", x)
	}
	if got, _ := s.lib.Get(id); got.Share.Plays != 3 {
		t.Error("the link counts", got.Share.Plays)
	}

	// Deleted for good: the hours stay, the video goes.
	s.must("alice", "POST", "/api/videos/"+id+"/trash", "", 200, nil)
	s.must("alice", "DELETE", "/api/videos/"+id, "", 204, nil)
	if x := get("30"); x.of(id) != nil || x.sum().Views != 3 || x.sum().Seconds != 90 {
		t.Errorf("deleted: %+v %+v", x.Videos, x.sum())
	}
	go0(500 * 24 * time.Hour)
	s.lib.sweepViews()
	if n := len(s.lib.views.Gone); n != 0 {
		t.Error("old days stay:", n)
	}
}

func TestStatisticsHidden(t *testing.T) {
	t.Parallel()
	s, end := open(t, t.TempDir())
	defer end()
	const boss = "boss:admins"
	s.must(boss, "PUT", "/api/hidden", `{"password":"open sesame"}`, 204, nil)
	w := s.with(boss, "", "POST", "/api/hidden/open", `{"password":"open sesame"}`)
	pass := passOf(w)
	if pass == "" {
		t.Fatal(w.Code, w.Body)
	}
	id := s.upload(boss, "x.mp4", h264(t, "12"), "")
	s.until(id, streamed)
	if c := s.with(boss, pass, "PATCH", "/api/videos/"+id, `{"title":"x","hidden":true}`); c.Code != 200 {
		t.Fatal(c.Code, c.Body)
	}
	if c := s.with(boss, pass, "PUT", "/api/videos/"+id+"/place", `{"at":11.9,"watched":11.9}`); c.Code != 204 {
		t.Fatal(c.Code, c.Body)
	}
	for _, x := range []struct {
		cookie, query string
		code          int
		has           bool
	}{{"", "", 200, false}, {pass, "", 200, false}, {"", "&hidden=1", 403, false}, {pass, "&hidden=1", 200, true}} {
		r := s.with(boss, x.cookie, "GET", "/api/statistics?days=7"+x.query, "")
		if b := r.Body.String(); r.Code != x.code || strings.Contains(b, id) != x.has || strings.Contains(b, `"seconds":11.9`) != x.has {
			t.Errorf("%+v: %d %s", x, r.Code, b)
		}
	}
	// Deleted, it leaves nothing in the totals.
	s.with(boss, pass, "POST", "/api/videos/"+id+"/trash", "")
	if c := s.with(boss, pass, "DELETE", "/api/videos/"+id, ""); c.Code != 204 {
		t.Fatal(c.Code, c.Body)
	}
	if len(s.lib.views.Gone) != 0 || len(s.lib.views.Videos) != 0 {
		t.Errorf("%+v", s.lib.views)
	}
}
