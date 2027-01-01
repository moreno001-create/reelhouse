package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// skips tells which video an upload was left out for; "" when it got in.
func (s *site) skips(who, name string, b []byte, extra string) (twin string, id string) {
	s.t.Helper()
	var r struct {
		ID   string
		Twin *Twin
	}
	c := s.do(who, "POST", "/api/uploads", fmt.Appendf(nil, `{"name":%q,"size":%d,"skip":true%s}`, name, len(b), extra), &r)
	if r.Twin != nil {
		return r.Twin.Title, ""
	}
	if c != 201 {
		s.t.Fatal(c)
	}
	id = r.ID
	r.Twin = nil
	if c := s.do(who, "PUT", "/api/uploads/"+id+"?at=0", b, &r); c != 200 {
		s.t.Fatal("piece", c)
	}
	if r.Twin != nil {
		for _, kind := range []string{".part", ".json"} {
			if _, err := os.Stat(s.lib.uploadPath(id, kind)); err == nil {
				s.t.Error("what was uploaded is still there")
			}
		}
		if _, ok := s.lib.Get(id); ok {
			s.t.Error("it got in all the same")
		}
		return r.Twin.Title, ""
	}
	return "", id
}

func TestSkipUploads(t *testing.T) {
	t.Parallel()
	s, end := open(t, t.TempDir())
	defer end()
	a, b := h264(t, "2"), h264(t, "3")
	file := filepath.Join(t.TempDir(), "a")
	_ = os.WriteFile(file, a, 0o600)
	said := fmt.Sprintf(`,"print":%q`, fingerprint(file))
	s.sees("bob")
	id := s.upload("alice", "beach.mp4", a, "")
	s.until(id, streamed)

	for _, extra := range []string{said, ""} { // the page found it, or couldn't
		if twin, _ := s.skips("bob", "other name.mp4", a, extra); twin != "beach" {
			t.Errorf("%q: %q", extra, twin)
		}
	}
	if twin, _ := s.skips("bob", "beach.mp4", b, ""); twin != "" {
		t.Error("another video with the same name is skipped")
	}
	if x := s.upload("bob", "asked for.mp4", a, ""); x == "" {
		t.Error("it's skipped without asking for that")
	} else {
		s.until(x, streamed)
		s.must("bob", "POST", "/api/videos/"+x+"/trash", "", 200, nil)
	}

	// In the trash, or not converted: it isn't here.
	s.must("alice", "POST", "/api/videos/"+id+"/trash", "", 200, nil)
	twin, again := s.skips("alice", "beach.mp4", a, said)
	if twin != "" {
		t.Error("the one in the trash counts")
	}
	s.until(again, streamed)
	bad := []byte("this isn't a video at all")
	x := s.upload("alice", "bad.mp4", bad, "")
	s.until(x, func(v Video) bool { return v.Status == Failed })
	if twin, _ := s.skips("alice", "bad.mp4", bad, ""); twin != "" {
		t.Error("one that couldn't be converted counts")
	}

	// A video for somebody else isn't told of, so it isn't skipped for it.
	c := h264(t, "2.5")
	s.until(s.upload("alice", "surprise.mp4", c, `,"only":["bob"]`), streamed)
	s.sees("carol")
	if twin, _ := s.skips("carol", "x.mp4", c, ""); twin != "" {
		t.Error("carol is told of", twin)
	}
	if twin, _ := s.skips("bob", "x.mp4", c, ""); twin != "surprise" {
		t.Error("bob:", twin)
	}
}

func TestSkipTwoAtOnce(t *testing.T) {
	t.Parallel()
	s, end := open(t, t.TempDir())
	defer end()
	a := h264(t, "2")
	first := s.begin("alice", "one.mp4", a, `,"skip":true,"print":"abc"`)
	var r struct {
		ID   string
		Twin *Twin
	}
	if s.do("alice", "POST", "/api/uploads", fmt.Appendf(nil, `{"name":"two.mp4","size":%d,"skip":true,"print":"abc"}`, len(a)), &r); r.Twin == nil || r.Twin.Title != "one" {
		t.Errorf("%+v", r)
	}
	// Somebody else's upload isn't told of; whichever is in first stays.
	other := s.begin("bob", "three.mp4", a, `,"skip":true,"print":"abc"`)
	for i, x := range []struct{ who, id string }{{"alice", first}, {"bob", other}} {
		r.Twin = nil
		if c := s.do(x.who, "PUT", "/api/uploads/"+x.id+"?at=0", a, &r); c != 200 || (r.Twin != nil) != (i == 1) {
			t.Errorf("%s: %d %+v", x.who, c, r)
		}
	}
	if n := len(s.lib.List()); n != 1 {
		t.Error(n, "videos")
	}
}

func TestSkipImports(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, end := open(t, dir)
	defer end()
	const root = "root:admins"
	a, b, old := h264(t, "2"), h264(t, "3"), time.Now().Add(-time.Hour)
	s.until(s.upload("alice", "beach.mp4", a, ""), streamed)
	put := func(name string, b []byte) {
		f := filepath.Join(dir, "import", name)
		_ = os.MkdirAll(filepath.Dir(f), 0o750)
		if err := os.WriteFile(f, b, 0o640); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(f, old, old)
	}
	put("a renamed.mp4", a)
	put("b.mp4", b)
	put("more/b again.mp4", b)
	var l struct{ Files []waitingFile }
	s.must(root, "GET", "/api/import", "", 200, &l)
	if f := l.Files; len(f) != 3 || f[0].Twin != "beach" || f[0].Gone || f[1].Twin+f[1].Copy != "" || f[2].Copy != "b.mp4" {
		t.Errorf("%+v", f)
	}
	const all = `{"files":["a renamed.mp4","b.mp4","more/b again.mp4"],"albums":true%s}`
	var r struct{ Added, Skipped int }
	s.must(root, "POST", "/api/import", fmt.Sprintf(all, `,"skip":true`), http.StatusOK, &r)
	if r.Added != 1 || r.Skipped != 2 || len(s.lib.List()) != 2 {
		t.Errorf("%+v", r)
	}
	for _, f := range []string{"a renamed.mp4", "more/b again.mp4"} { // nothing of the owner's is deleted
		if _, err := os.Stat(filepath.Join(dir, "import", f)); err != nil {
			t.Error(err)
		}
	}
	s.must(root, "POST", "/api/import", fmt.Sprintf(all, ""), http.StatusOK, &r)
	if r.Added != 2 || r.Skipped != 0 {
		t.Errorf("without skipping: %+v", r)
	}
	for _, v := range s.lib.List() {
		s.until(v.ID, settled)
	}
}
