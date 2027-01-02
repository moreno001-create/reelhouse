package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// What's watched, counted for the statistics page. It says how much, not by whom: of people only a mark is kept, to
// count each once, and no page gets that.

const dayForm = "2006-01-02"
const daysKept = 400

// Viewed is what was watched of a video on one day.
type Viewed struct {
	Views    int     `json:"views,omitempty"`
	Links    int     `json:"links,omitempty"`    // started through a share link, which isn't measured any further
	Finished int     `json:"finished,omitempty"` // to the end
	Seconds  float64 `json:"seconds,omitempty"`
}

func (d *Viewed) add(x *Viewed) {
	d.Views, d.Links, d.Finished, d.Seconds = d.Views+x.Views, d.Links+x.Links, d.Finished+x.Finished, d.Seconds+x.Seconds
}

// Viewer is someone who watched a video, without who.
type Viewer struct {
	Last string `json:"last"`           // the day
	Open bool   `json:"open,omitempty"` // not at the end yet: going on later is the same view
}

type Views struct {
	Days   map[string]*Viewed `json:"days"`
	People map[string]*Viewer `json:"people,omitempty"`
}

// sitting is someone watching a video now; only in memory.
type sitting struct {
	last    time.Time
	seconds float64
	counted bool
	goesOn  bool // with a view that was counted before
}

type views struct {
	Since  time.Time          `json:"since"`
	Videos map[string]*Views  `json:"videos"`
	Gone   map[string]*Viewed `json:"gone,omitempty"` // of deleted videos, together; hidden ones leave nothing

	now map[string]*sitting
}

func (l *Library) openViews() error {
	b, err := os.ReadFile(filepath.Join(l.dir, "views.json"))
	if err == nil {
		err = json.Unmarshal(b, &l.views)
	}
	x := &l.views
	if x.Videos == nil {
		x.Videos = map[string]*Views{}
	}
	if x.Gone == nil {
		x.Gone = map[string]*Viewed{}
	}
	x.now = map[string]*sitting{}
	if errors.Is(err, os.ErrNotExist) {
		x.Since = time.Now()
		l.saveViews()
		return nil
	}
	return err
}

// saveViews is called with the lock held.
func (l *Library) saveViews() {
	if err := writeJSONFile(filepath.Join(l.dir, "views.json"), &l.views); err != nil {
		log.Printf("Saving what's watched: %v", err)
	}
}

func (l *Library) viewsOf(id string) *Views {
	x := l.views.Videos[id]
	if x == nil {
		x = &Views{Days: map[string]*Viewed{}, People: map[string]*Viewer{}}
		l.views.Videos[id] = x
	}
	if x.People == nil {
		x.People = map[string]*Viewer{}
	}
	return x
}

func dayOf(m map[string]*Viewed, day string) *Viewed {
	if m[day] == nil {
		m[day] = &Viewed{}
	}
	return m[day]
}

func (l *Library) markOf(name, id string) string {
	m := hmac.New(sha256.New, l.secret)
	m.Write([]byte("viewer\n" + id + "\n" + name))
	return hex.EncodeToString(m.Sum(nil)[:8])
}

// count adds what someone watched since their page last told: a view is ten seconds or more, or half of a short video.
// before is where they were until now (called with the lock held).
func (l *Library) count(p Person, v *Video, before *Place, at, watched float64, done bool) {
	now, key := l.clock(), p.Name+"|"+v.ID
	day := now.Format(dayForm)
	s := l.views.now[key]
	start := at - watched
	if s == nil || now.Sub(s.last) > 30*time.Minute || s.counted && before != nil && before.Done && start < before.At/2 {
		for k, o := range l.views.now { // whoever stopped long ago
			if now.Sub(o.last) > 30*time.Minute {
				delete(l.views.now, k)
			}
		}
		w := l.viewsOf(v.ID).People[l.markOf(p.Name, v.ID)]
		s = &sitting{goesOn: w != nil && w.Open && before != nil && start > 5 && start > before.At-60 && start < before.At+60}
		l.views.now[key] = s
	} else {
		watched = min(watched, now.Sub(s.last).Seconds()+5)
	}
	if watched = min(watched, 60); !(watched > 0) { // also what isn't a number
		watched = 0
	}
	s.last, s.seconds = now, s.seconds+watched
	x := l.viewsOf(v.ID)
	d, mark := dayOf(x.Days, day), l.markOf(p.Name, v.ID)
	d.Seconds += watched
	if !s.counted && s.seconds >= min(10, v.Result.Duration/2) {
		s.counted = true
		if !s.goesOn {
			d.Views++
		}
		x.People[mark] = &Viewer{Open: true}
	}
	if w := x.People[mark]; w != nil && s.counted {
		w.Last = day
		if done && w.Open {
			w.Open = false
			d.Finished++
		}
	}
	if watched > 0 || done {
		l.saveViews()
	}
}

// countLink adds a start through a share link (called with the lock held).
func (l *Library) countLink(id string) {
	dayOf(l.viewsOf(id).Days, l.clock().Format(dayForm)).Links++
	l.saveViews()
}

// forgetViews is for a video that's deleted for good: the time spent on it stays in the totals, unless it was hidden
// (called with the lock held).
func (l *Library) forgetViews(v *Video) {
	x := l.views.Videos[v.ID]
	if x == nil {
		return
	}
	if !v.Hidden {
		for day, d := range x.Days {
			dayOf(l.views.Gone, day).add(d)
		}
	}
	delete(l.views.Videos, v.ID)
	l.saveViews()
}

// sweepViews drops the days that are too long ago for any statistic.
func (l *Library) sweepViews() {
	l.mu.Lock()
	defer l.mu.Unlock()
	first, n := l.clock().AddDate(0, 0, -daysKept).Format(dayForm), 0
	drop := func(m map[string]*Viewed) {
		for day := range m {
			if day < first {
				delete(m, day)
				n++
			}
		}
	}
	drop(l.views.Gone)
	for _, x := range l.views.Videos {
		drop(x.Days)
	}
	if n > 0 {
		l.saveViews()
	}
}

// VideoViews is a video in the statistics.
type VideoViews struct {
	ID string `json:"id"`
	Viewed
	People int  `json:"people"`
	Before bool `json:"before,omitempty"` // watched at some time, perhaps before it was counted
}

var spans = []string{"7", "30", "365"}

// statistics are for admins: of the hidden section only while it's open, and apart.
func (s *Server) statistics(w http.ResponseWriter, r *http.Request, p Person) error {
	if !p.Admin {
		return problem{http.StatusForbidden, "only admins can see this"}
	}
	hidden := r.URL.Query().Get("hidden") == "1"
	if hidden && !p.Open {
		return errLocked
	}
	n := slices.Index(spans, r.URL.Query().Get("days"))
	if n < 0 {
		return errors.New("choose one of the listed periods")
	}
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	today := l.clock()
	noon := time.Date(today.Year(), today.Month(), today.Day(), 12, 0, 0, 0, today.Location()) // the hour the clocks don't change at
	type day struct {
		Day string `json:"day"`
		Viewed
	}
	days, at := make([]day, []int{7, 30, 365}[n]), map[string]int{}
	for i := range days {
		days[i].Day = noon.AddDate(0, 0, i+1-len(days)).Format(dayForm)
		at[days[i].Day] = i
	}
	add := func(m map[string]*Viewed, all *Viewed) {
		for d, x := range m {
			if i, ok := at[d]; ok {
				days[i].add(x)
				all.add(x)
			}
		}
	}
	was := map[string]bool{}
	for _, m := range l.people {
		for id := range m.Places {
			was[id] = true
		}
	}
	for _, t := range l.tvs {
		for id := range t.Places {
			was[id] = true
		}
	}
	videos := []VideoViews{}
	for id, v := range l.videos {
		if v.Hidden != hidden || !v.seenBy(p) {
			continue
		}
		x := VideoViews{ID: id, Before: was[id] || v.Share != nil && v.Share.Plays > 0}
		if c := l.views.Videos[id]; c != nil {
			add(c.Days, &x.Viewed)
			x.Before = x.Before || len(c.People) > 0
			for _, d := range c.Days {
				x.Before = x.Before || d.Links > 0
			}
			for _, o := range c.People {
				if o.Last >= days[0].Day {
					x.People++
				}
			}
		}
		if v.Deleted == nil && v.Result != nil {
			videos = append(videos, x)
		}
	}
	if !hidden {
		add(l.views.Gone, &Viewed{})
	}
	reply(w, http.StatusOK, map[string]any{"since": l.views.Since, "days": days, "videos": videos})
	return nil
}
