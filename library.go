package main

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// A video's states. A conversion that stops for good is "failed", with the reason in Error.
const (
	Checking   = "checking"
	Queued     = "queued"
	Converting = "converting"
	Ready      = "ready"
	Failed     = "failed"
)

// Video is one video: its folder (videos/<id>) holds video.json, source (what was uploaded), video.mp4 (what plays),
// picture.jpg, and hls (the same in several qualities).
type Video struct {
	ID          string     `json:"id"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Owner       string     `json:"owner"`
	OwnerName   string     `json:"ownerName"`
	File        string     `json:"file"` // what it was called when it was uploaded
	Added       time.Time  `json:"added"`
	Recorded    *time.Time `json:"recorded,omitempty"`
	Status      string     `json:"status"`
	Error       string     `json:"error,omitempty"`
	MaxShort    int        `json:"maxShort"`       // 1080 for "at most 1080p", 0 to keep its size
	Private     bool       `json:"private"`        // only for people with an account, also when the site is open to anyone
	Only        []string   `json:"only,omitempty"` // only for these people (and its owner and admins), empty for everyone

	Hidden       bool       `json:"hidden,omitempty"`  // in the hidden section: see hidden.go
	Share        *Share     `json:"share,omitempty"`   // the link that opens it without an account
	Trim         *Trim      `json:"trim,omitempty"`    // the part to keep
	Trimmed      *Trim      `json:"trimmed,omitempty"` // the part that Result is
	Made         string     `json:"made,omitempty"`    // changes when Result does
	Preview      *Preview   `json:"preview,omitempty"`
	Subs         *Subs      `json:"subs,omitempty"`
	Chapters     []Chapter  `json:"chapters,omitempty"`
	Show         *Episode   `json:"show,omitempty"`    // where it is in a series, if someone said so
	Episode      *Episode   `json:"episode,omitempty"` // the same, or as its name says: only in what's sent
	Intro        *Intro     `json:"intro,omitempty"`
	Heard        string     `json:"heard,omitempty"`        // the result its opening was looked for in
	Clips        []Clip     `json:"clips,omitempty"`        // highlights: the parts of other videos it's made from
	Print        string     `json:"print,omitempty"`        // tells whether a file is the one this was made from
	Comments     []Comment  `json:"comments,omitempty"`     // never changed in place: copies share them
	Hearts       []string   `json:"hearts,omitempty"`       // who likes it
	One          bool       `json:"one,omitempty"`          // only one size: no smaller copies for streaming
	KeepSource   bool       `json:"keepSource"`             // keep the uploaded file after converting
	HasSource    bool       `json:"hasSource"`              // the uploaded file is still there
	KeepOriginal bool       `json:"keepOriginal,omitempty"` // when it's HEVC or AV1, keep that as a quality
	Original     *Original  `json:"original,omitempty"`
	Picture      int        `json:"picture"`    // 0 without one; changes when the picture does
	OwnPicture   bool       `json:"ownPicture"` // someone chose the picture
	Source       *Info      `json:"source"`     // the uploaded file
	Result       *Info      `json:"result"`     // the one that plays
	Plan         *Plan      `json:"plan"`       // what is (or was) done to it
	Took         float64    `json:"took"`       // seconds of converting
	Streams      *Streams   `json:"streams"`    // the same in several qualities
	Deleted      *time.Time `json:"deleted"`    // in the trash since then
	Progress     *Progress  `json:"progress"`   // while converting
	Place        int        `json:"place"`      // in the queue, from 1
}

// Trim is a part of the uploaded video, in seconds.
type Trim struct {
	From float64 `json:"from"`
	To   float64 `json:"to"`
}

func (t *Trim) length(whole float64) float64 {
	if t == nil {
		return whole
	}
	return max(0, min(t.To, whole)-t.From)
}

// Library is all the videos, in memory, each saved in its own folder.
type Library struct {
	dir     string
	threads int
	minFree int64

	mu       sync.Mutex
	videos   map[string]*Video
	queue    []string
	wake     chan struct{}
	now      map[string]bool // in the queue, and asked for by day too
	clock    func() time.Time
	stopping map[string]context.CancelFunc // the conversions under way
	uploads  map[string]*Upload

	streamQueue []string
	streamWake  chan struct{}
	streaming   *streamJob // the one under way

	albums  map[string]*Album
	people  map[string]*Member
	secret  []byte
	guesses map[string]guesses // at the passwords of links

	ai        *translator
	helper    *helper
	whisper   string // the speech model's program, "" without one
	autoSubs  bool   // make subtitles for every video
	modelWait time.Time
	extra     *extraJob // the one under way
	extraWake chan struct{}
	spokenMu  sync.Mutex
	spoken    map[string]spoken // the subtitles' words, for searching

	rooms      map[string]*room
	tv         map[string]tvPass
	lives      map[string]*Live
	obsAddress string           // where OBS sends to, empty when it can't
	ended      map[string]*Live // for a moment, for who is still watching the end
	smallMu    sync.Mutex       // one smaller file is made at a time

	pushKey    *ecdsa.PrivateKey
	fresh      []string // new videos nobody was told about yet
	freshTimer *time.Timer

	looks    looks
	troubles troubles
	views    views
	tvs      []*TV
	asking   map[string]*asking // by their secrets

	setMu    sync.Mutex // never held while waiting for mu
	settings Settings
	passes   map[string]*hiddenPass

	events *Events
	checks chan struct{} // how many files are looked at at once
}

const trashDays = 14

var idRe = regexp.MustCompile(`^[a-z0-9]{12}$`)

func newID() string { return strings.ToLower(rand.Text()[:12]) }

func OpenLibrary(dir string, threads int, minFree int64) (*Library, error) {
	l := &Library{dir: dir, threads: threads, minFree: minFree, videos: map[string]*Video{}, wake: make(chan struct{}, 1),
		now: map[string]bool{}, clock: time.Now, asking: map[string]*asking{}, looks: looks{of: map[string]look{}},
		stopping: map[string]context.CancelFunc{}, uploads: map[string]*Upload{}, streamWake: make(chan struct{}, 1), events: NewEvents(), checks: make(chan struct{}, 2),
		albums: map[string]*Album{}, people: map[string]*Member{}, guesses: map[string]guesses{}, extraWake: make(chan struct{}, 1), spoken: map[string]spoken{},
		rooms: map[string]*room{}, tv: map[string]tvPass{}, lives: map[string]*Live{}, ended: map[string]*Live{}, passes: map[string]*hiddenPass{}}
	for _, d := range []string{"videos", "uploads", "import", "live"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o750); err != nil {
			return nil, err
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, "videos"))
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !idRe.MatchString(e.Name()) {
			continue
		}
		b, err := os.ReadFile(l.path(e.Name(), "video.json"))
		var v Video
		if err != nil || json.Unmarshal(b, &v) != nil || v.ID != e.Name() {
			log.Printf("videos/%s has no readable video.json: left alone", e.Name())
			continue
		}
		l.videos[v.ID] = &v
	}
	// Unreadable, they mustn't be written over: better to stop and say so.
	for name, open := range map[string]func() error{"albums.json": l.openAlbums, "people.json": l.openPeople, "secret": l.openSecret, "push.key": l.openPushKey, "settings.json": l.openSettings, "views.json": l.openViews, "tvs.json": l.openTVs} {
		if err := open(); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	l.openUploads()
	l.openTroubles()
	l.openLives()
	return l, nil
}

func (l *Library) path(id, file string) string { return filepath.Join(l.dir, "videos", id, file) }

func (l *Library) save(v *Video) {
	c := *v
	c.Progress, c.Place, c.Episode = nil, 0, nil
	if c.Streams != nil && c.Streams.Progress != nil {
		st := *c.Streams
		st.Progress = nil
		c.Streams = &st
	}
	if err := writeJSONFile(l.path(v.ID, "video.json"), c); err != nil {
		log.Printf("Saving %s: %v", v.ID, err)
	}
}

func writeJSONFile(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, b, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// view is a copy to send (called with the lock held).
func (l *Library) view(v *Video) Video {
	c := *v
	c.Place = slices.Index(l.queue, v.ID) + 1
	c.Episode = v.episode()
	return c
}

// changed saves a video and tells the open pages (called with the lock held).
func (l *Library) changed(v *Video) {
	l.save(v)
	l.tell(v)
	l.tellAlbumsOf(v.ID) // who sees it may have changed
	l.wakeExtras()
}

// tell tells the open pages about a video, each what its viewer may know (called with the lock held).
func (l *Library) tell(v *Video) {
	c := l.view(v)
	l.events.SendEach("video", func(p Person) any {
		if x := c.viewFor(p); x != nil {
			return x
		}
		return nil
	}, map[string]string{"id": c.ID})
}

// tellProgress tells who may see a video how far its conversion is (called with the lock held).
func (l *Library) tellProgress(kind string, v *Video, x Progress) {
	c := *v
	l.events.SendEach(kind, func(p Person) any {
		if p.Guest || !c.seenBy(p) {
			return nil
		}
		return map[string]any{"id": c.ID, "progress": x}
	}, nil)
}

func (l *Library) List() []Video {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Video, 0, len(l.videos))
	for _, v := range l.videos {
		out = append(out, l.view(v))
	}
	slices.SortFunc(out, func(a, b Video) int { return b.Added.Compare(a.Added) })
	return out
}

func (l *Library) Get(id string) (Video, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	v, ok := l.videos[id]
	if !ok {
		return Video{}, false
	}
	return l.view(v), true
}

var errNotFound = errors.New("that video isn't here any more")

// Change changes a video, saves it and tells the open pages.
func (l *Library) Change(id string, f func(v *Video) error) (Video, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	v, ok := l.videos[id]
	if !ok {
		return Video{}, errNotFound
	}
	if err := f(v); err != nil {
		return Video{}, err
	}
	l.changed(v)
	return l.view(v), nil
}

// add takes in a finished upload: the file is looked at, then queued.
func (l *Library) add(v *Video) {
	l.videos[v.ID] = v
	l.changed(v)
	go l.check(v.ID)
}

// check finds out what an uploaded file is made of and what to do with it.
func (l *Library) check(id string) {
	l.checks <- struct{}{}
	defer func() { <-l.checks }()
	v, ok := l.Get(id)
	if !ok {
		return
	}
	in, err := probe(context.Background(), l.path(id, "source"), v.File)
	pictured := false
	if err == nil && !v.OwnPicture {
		pictured = picture(context.Background(), in, l.path(id, "source"), l.path(id, "picture.jpg"), min(3, in.Duration/10)) == nil
	}
	_, _ = l.Change(id, func(v *Video) error {
		if err != nil {
			v.Status, v.Error = Failed, sentence(err)
			if v.Result != nil {
				v.Status, v.Trim = Ready, v.Trimmed
			}
			return nil
		}
		v.Source, v.Plan, v.Error = in, planFor(in, v.MaxShort, v.Trim), ""
		if !in.recorded.IsZero() && in.recorded.Year() > 1980 {
			v.Recorded = &in.recorded
		}
		if pictured {
			v.Picture++
		}
		if v.Deleted == nil {
			l.enqueue(v)
		}
		return nil
	})
}

func sentence(err error) string {
	s := err.Error()
	return strings.ToUpper(s[:1]) + strings.TrimSuffix(s[1:], ".") + "."
}

// enqueue puts a video at the end of the queue; one that's kept as it is takes a moment, so it goes before the ones that
// are converted (called with the lock held).
func (l *Library) enqueue(v *Video) {
	v.Status, v.Error, v.Progress = Queued, "", nil
	if !slices.Contains(l.queue, v.ID) {
		at := len(l.queue)
		if v.quick() {
			if i := slices.IndexFunc(l.queue, func(id string) bool { x := l.videos[id]; return x != nil && !x.quick() && !l.now[id] }); i >= 0 {
				at = i
			}
		}
		l.queue = slices.Insert(l.queue, at, v.ID)
		l.tellQueue()
	}
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// unqueue takes a video out of the queue, or stops its conversion (called with the lock held).
func (l *Library) unqueue(id string) {
	l.pauseStreams(id)
	l.stopExtra(id)
	l.queue = slices.DeleteFunc(l.queue, func(x string) bool { return x == id })
	delete(l.now, id)
	if stop := l.stopping[id]; stop != nil {
		stop()
	}
}

// tellQueue tells the open pages the new places in the queue (called with the lock held).
func (l *Library) tellQueue() {
	for _, id := range l.queue {
		if v := l.videos[id]; v != nil {
			l.tell(v)
		}
	}
}

// Run converts the queued videos, one at a time, until ctx ends. What was cut off when the program last stopped is
// done again.
func (l *Library) Run(ctx context.Context) {
	l.mu.Lock()
	var again []*Video
	for _, v := range l.videos {
		if v.Deleted == nil && (v.Status == Queued || v.Status == Converting || v.Status == Checking) {
			again = append(again, v)
		}
	}
	slices.SortFunc(again, func(a, b *Video) int { return a.Added.Compare(b.Added) })
	for _, v := range again {
		if v.Status == Checking {
			go l.check(v.ID)
		} else {
			l.enqueue(v)
		}
	}
	l.mu.Unlock()
	go l.sweep(ctx)
	for {
		l.mu.Lock()
		id := l.nextInLine()
		l.mu.Unlock()
		if id != "" {
			l.convert(ctx, id)
			if ctx.Err() != nil {
				return
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-l.wake:
		case <-time.After(restLook):
		}
	}
}

func (l *Library) convert(ctx context.Context, id string) {
	job, stop := context.WithCancel(ctx)
	defer stop()
	l.mu.Lock()
	v := l.videos[id]
	if v == nil || v.Deleted != nil || !v.HasSource && len(v.Clips) == 0 {
		l.mu.Unlock()
		return
	}
	l.stopping[id] = stop
	v.Status, v.Progress = Converting, &Progress{}
	maxShort, name, ownPicture, trim, keep := v.MaxShort, v.File, v.OwnPicture, v.Trim, v.KeepOriginal
	var original *Original
	var clips []Clip
	if !v.HasSource {
		clips = v.Clips
	}
	joined := *cmp.Or(v.Plan, &Plan{})
	l.changed(v)
	l.tellQueue()
	l.mu.Unlock()

	began := time.Now()
	src, part := l.path(id, "source"), l.path(id, "converting.mp4")
	var in, result *Info
	var plan *Plan
	pictured := false
	err := func() error {
		var err error
		last := time.Time{}
		tell := func(p Progress) {
			if time.Since(last) < 400*time.Millisecond && p.Percent < 100 {
				return
			}
			last = time.Now()
			l.mu.Lock()
			defer l.mu.Unlock()
			if v := l.videos[id]; v != nil && v.Status == Converting {
				v.Progress = &p
				l.tellProgress("progress", v, p)
			}
		}
		var want float64
		if clips != nil {
			plan, want = &joined, clipsLength(clips)
			err = l.joinClips(job, clips, plan, part, tell)
		} else {
			if in, err = probe(job, src, name); err != nil {
				return err
			}
			if free := freeSpace(l.dir); free < l.minFree+in.Size/4 {
				return errors.New("there isn't enough room on the drive to convert it")
			}
			plan, want = planFor(in, maxShort, trim), trim.length(in.Duration)
			err = l.convertBest(job, in, plan, trim, id, tell)
		}
		if err != nil {
			return err
		}
		if result, err = probe(job, part, "video.mp4"); err != nil {
			return errors.New("the converted video can't be read")
		}
		// A file cut short is converted without an error up to where it ends; a far shorter result is a failure.
		if want > 10 && result.Duration < want*0.9 {
			return errors.New("the converted video came out too short: the uploaded file may be damaged")
		}
		if !ownPicture {
			pictured = picture(job, result, part, l.path(id, "picture.jpg"), min(3, result.Duration/10)) == nil
		}
		if clips == nil && keep && worthKeeping(in, plan, maxShort, trim) {
			if original = l.makeOriginal(job, id, in, plan, src); job.Err() != nil {
				return job.Err()
			}
		}
		return os.Rename(part, l.path(id, "video.mp4"))
	}()
	if err != nil {
		_ = os.Remove(part)
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.stopping, id)
	v = l.videos[id]
	if v == nil {
		return // deleted for good meanwhile
	}
	v.Progress = nil
	first := v.Result == nil
	switch {
	case ctx.Err() != nil: // the program is stopping: carry on after it starts
		v.Status = Queued
	case job.Err() != nil && v.Deleted != nil: // put in the trash meanwhile: done again if it's taken out
		v.Status = Queued
	case job.Err() != nil:
		v.Status, v.Error = Failed, wasStopped
	case err != nil:
		v.Status, v.Error = Failed, sentence(err)
		log.Printf("%s (%s) wasn't converted: %v", v.name(), id, err)
		l.notify(v, "ready", "", "“"+v.Title+"” couldn't be converted", "#/v/"+id, []string{v.Owner})
	default:
		v.Status, v.Error, v.Result, v.Plan, v.Source, v.Took = Ready, "", result, plan, in, time.Since(began).Seconds()
		if v.Original = original; original == nil {
			_ = os.Remove(l.path(id, "original.mp4"))
		}
		l.stopExtra(id)
		l.remade(v, trim)
		if pictured {
			v.Picture++
		}
		// The same pictures and sound in another wrapping: the uploaded file has nothing more to offer.
		if !v.KeepSource || plan.Mode == "copy" {
			_ = os.Remove(src)
			v.HasSource = false
		}
		l.wantStreams(v)
		if first {
			l.notify(v, "ready", "", "“"+v.Title+"” is ready to watch", "#/v/"+id, []string{v.Owner})
			l.arrived(v)
		}
	}
	if v.Status == Failed && v.Result != nil {
		v.Status, v.Trim = Ready, v.Trimmed // it was being converted again: the earlier result still plays
	}
	l.changed(v)
}

// remade notes that a video has a new result: the subtitles have to fit it (called with the lock held).
func (l *Library) remade(v *Video, trim *Trim) {
	before := v.Made
	moved := 0.0
	if v.Trimmed != nil {
		moved += v.Trimmed.From
	}
	if trim != nil {
		moved -= trim.From
	}
	same := moved == 0 && v.Trimmed.length(1e9) == trim.length(1e9)
	v.Made, v.Trimmed = newID(), trim
	if !same {
		v.Chapters = moveChapters(v.Chapters, moved, v.Result.Duration)
		v.Intro = nil
	}
	if s := v.Subs; s != nil && before+s.Version != "" && !same && s.Status == Ready {
		if s.Own {
			b, err := os.ReadFile(l.path(v.ID, "subtitles.vtt"))
			if err == nil && l.writeCues(v.ID, moveCues(readCues(string(b)), moved, v.Result.Duration)) == nil {
				c := *s
				c.Version, c.Others = newID(), nil
				v.Subs = &c
			}
		} else {
			v.Subs = &Subs{Status: Queued}
		}
	}
}

// Trash moves a video to the trash, or takes it out again.
func (l *Library) Trash(id string, in bool) (Video, error) {
	return l.Change(id, func(v *Video) error {
		if !in {
			v.Deleted = nil
			if v.Status != Ready && v.Status != Failed {
				if v.Source == nil && len(v.Clips) == 0 {
					v.Status = Checking
					go l.check(id)
				} else {
					l.enqueue(v)
				}
			}
			if v.Status == Ready && (v.Streams == nil || v.Streams.Status == Queued || v.Streams.Status == Making) {
				l.wantStreams(v) // it was cut off by the trash
			}
			return nil
		}
		if v.Deleted == nil {
			now := time.Now()
			v.Deleted = &now
			l.unqueue(id)
		}
		return nil
	})
}

// Erase deletes a video's files for good.
func (l *Library) Erase(id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !idRe.MatchString(id) || l.videos[id] == nil {
		return errNotFound
	}
	l.unqueue(id)
	if err := os.RemoveAll(filepath.Join(l.dir, "videos", id)); err != nil {
		return err
	}
	l.forgetViews(l.videos[id])
	delete(l.videos, id)
	for _, a := range l.albums {
		if slices.Contains(a.Videos, id) {
			a.Videos = slices.DeleteFunc(slices.Clone(a.Videos), func(x string) bool { return x == id })
			l.saveAlbums()
			l.tellAlbum(a)
		}
	}
	for _, m := range l.people {
		if _, ok := m.Places[id]; ok {
			delete(m.Places, id)
			l.savePeople()
		}
	}
	for _, t := range l.tvs {
		if _, ok := t.Places[id]; ok {
			delete(t.Places, id)
			l.saveTVs()
		}
	}
	l.spokenMu.Lock()
	delete(l.spoken, id)
	l.spokenMu.Unlock()
	for _, r := range l.rooms {
		if r.Video == id {
			l.endRoom(r)
		}
	}
	l.events.Send("gone", map[string]string{"id": id})
	return nil
}

// sweep empties old things out of the trash, and uploads nobody finished, every hour.
func (l *Library) sweep(ctx context.Context) {
	for {
		l.sweepOnce(time.Now())
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}

func (l *Library) sweepOnce(now time.Time) {
	for _, v := range l.List() {
		if v.Deleted != nil && now.Sub(*v.Deleted) > trashDays*24*time.Hour {
			log.Printf("Emptying the trash: %s (%s)", v.name(), v.ID)
			_ = l.Erase(v.ID)
		}
	}
	l.sweepUploads(now)
	l.sweepSmall(now)
	l.sweepViews()
}

func freeSpace(dir string) int64 {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return 0
	}
	return int64(st.Bavail) * int64(st.Bsize)
}

func totalSpace(dir string) int64 {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return 0
	}
	return int64(st.Blocks) * int64(st.Bsize)
}
