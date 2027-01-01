package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Upload is a file on its way in. It comes in pieces, each added at the end, so it can go on after the connection was
// lost, the page was closed, or this program was restarted. The video gets the upload's id.
type Upload struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Size         int64     `json:"size"`
	Modified     int64     `json:"modified"` // with the name and size, tells whether a chosen file is this one
	Title        string    `json:"title"`
	MaxShort     int       `json:"maxShort"`
	One          bool      `json:"one"` // no smaller copies for streaming
	KeepSource   bool      `json:"keepSource"`
	KeepOriginal bool      `json:"keepOriginal"`
	Private      bool      `json:"private"`
	Only         []string  `json:"only,omitempty"`
	Hidden       bool      `json:"hidden,omitempty"`
	Album        string    `json:"album,omitempty"` // put it in this one when it's in
	Owner        string    `json:"owner"`
	OwnerName    string    `json:"ownerName"`
	Print        string    `json:"print,omitempty"` // what the page found, when it could
	Skip         bool      `json:"skip,omitempty"`  // leave it out when there's a video of the same file
	Started      time.Time `json:"started"`
	Got          int64     `json:"got"`

	busy sync.Mutex // one piece at a time
	gone bool

	admin bool // its owner was one when it began
}

const uploadDays = 7

func (l *Library) uploadPath(id, kind string) string { return filepath.Join(l.dir, "uploads", id+kind) }

func (l *Library) openUploads() {
	files, _ := filepath.Glob(filepath.Join(l.dir, "uploads", "*.json"))
	for _, f := range files {
		var u Upload
		b, err := os.ReadFile(f)
		if err != nil || json.Unmarshal(b, &u) != nil || !idRe.MatchString(u.ID) {
			continue
		}
		if fi, err := os.Stat(l.uploadPath(u.ID, ".part")); err == nil {
			u.Got = fi.Size()
			l.uploads[u.ID] = &u
		}
	}
}

// StartUpload says what the file is the same as when that's why it isn't wanted.
func (l *Library) StartUpload(u *Upload, p Person) (*Twin, error) {
	u.Name = filepath.Base(strings.ReplaceAll(u.Name, "\\", "/"))
	if u.Size <= 0 {
		return nil, errors.New("that file is empty")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if u.Skip {
		if t := l.double(p, u.Name, u.Size, u.Print); t != nil {
			return t, nil
		}
	}
	var coming int64 // what other uploads still need
	for _, x := range l.uploads {
		coming += x.Size - x.Got
	}
	if free := freeSpace(l.dir); free < u.Size+coming+l.minFree {
		return nil, fmt.Errorf("there isn't enough room for it: %s is free, and %s of that is kept free for the server's other apps",
			sizeText(free-coming), sizeText(l.minFree))
	}
	u.ID, u.Started, u.Got = newID(), time.Now(), 0
	if u.Title = strings.TrimSpace(u.Title); u.Title == "" {
		u.Title = titleFrom(u.Name)
	}
	f, err := os.OpenFile(l.uploadPath(u.ID, ".part"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return nil, err
	}
	f.Close()
	if err := writeJSONFile(l.uploadPath(u.ID, ".json"), u); err != nil {
		return nil, err
	}
	l.uploads[u.ID] = u
	return nil, nil
}

func titleFrom(file string) string {
	t := strings.TrimSpace(strings.ReplaceAll(strings.TrimSuffix(file, filepath.Ext(file)), "_", " "))
	if t == "" {
		return "Untitled"
	}
	return t
}

func (l *Library) Upload(id string) *Upload {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.uploads[id]
}

// UploadsOf lists someone's unfinished uploads.
func (l *Library) UploadsOf(p Person) []*Upload {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []*Upload{}
	for _, u := range l.uploads {
		if u.Owner == p.Name && (!u.Hidden || p.Open) {
			c := &Upload{ID: u.ID, Name: u.Name, Size: u.Size, Modified: u.Modified, Title: u.Title, MaxShort: u.MaxShort, One: u.One, KeepSource: u.KeepSource, KeepOriginal: u.KeepOriginal, Private: u.Private, Only: u.Only, Hidden: u.Hidden, Album: u.Album,
				Owner: u.Owner, OwnerName: u.OwnerName, Started: u.Started, Got: u.Got}
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b *Upload) int { return a.Started.Compare(b.Started) })
	return out
}

// errOffset says a piece doesn't start where the file ends.
var errOffset = errors.New("that piece doesn't follow the last one")

// Piece adds a piece that starts at offset. It says how much there is now, and whether that was all of it. A file that
// turns out to be here already is left out again, when that was asked for.
func (l *Library) Piece(u *Upload, p Person, offset int64, r io.Reader) (got int64, done bool, twin *Twin, err error) {
	u.busy.Lock()
	defer u.busy.Unlock()
	if u.gone {
		return u.Got, false, nil, errNotFound
	}
	if offset != u.Got {
		return u.Got, false, nil, errOffset
	}
	f, err := os.OpenFile(l.uploadPath(u.ID, ".part"), os.O_WRONLY, 0o640)
	if err != nil {
		return u.Got, false, nil, err
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		f.Close()
		return u.Got, false, nil, err
	}
	n, err := io.Copy(f, io.LimitReader(r, u.Size-offset))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	u.Got += n // also when the connection broke: what came in counts
	if err != nil || u.Got < u.Size {
		return u.Got, false, nil, err
	}
	print := fingerprint(l.uploadPath(u.ID, ".part"))
	if u.Skip {
		if v := l.twin(p, u.Name, u.Size, print); v != nil && v.here() {
			u.gone = true
			delete(l.uploads, u.ID)
			_ = os.Remove(l.uploadPath(u.ID, ".part"))
			_ = os.Remove(l.uploadPath(u.ID, ".json"))
			return u.Got, true, &Twin{ID: v.ID, Title: v.Title}, nil
		}
	}
	// All there: it becomes a video.
	if err := os.MkdirAll(filepath.Join(l.dir, "videos", u.ID), 0o750); err != nil {
		return u.Got, false, nil, err
	}
	if err := os.Rename(l.uploadPath(u.ID, ".part"), l.path(u.ID, "source")); err != nil {
		return u.Got, false, nil, err
	}
	u.gone = true
	delete(l.uploads, u.ID)
	l.add(&Video{ID: u.ID, Print: print, Title: u.Title, Owner: u.Owner, OwnerName: u.OwnerName, File: u.Name, Added: time.Now(), Status: Checking,
		MaxShort: u.MaxShort, One: u.One, KeepSource: u.KeepSource, KeepOriginal: u.KeepOriginal, Private: u.Private, Only: u.Only, Hidden: u.Hidden, HasSource: true})
	if a := l.albums[u.Album]; a != nil && (a.Open || a.Owner == u.Owner || u.admin) {
		l.addTo(a, u.ID)
		l.saveAlbums()
		l.tellAlbum(a)
	}
	_ = os.Remove(l.uploadPath(u.ID, ".json"))
	return u.Got, true, nil, nil
}

func (l *Library) CancelUpload(u *Upload) {
	u.busy.Lock()
	defer u.busy.Unlock()
	if u.gone {
		return
	}
	u.gone = true
	l.mu.Lock()
	delete(l.uploads, u.ID)
	l.mu.Unlock()
	_ = os.Remove(l.uploadPath(u.ID, ".part"))
	_ = os.Remove(l.uploadPath(u.ID, ".json"))
}

func (l *Library) sweepUploads(now time.Time) {
	l.mu.Lock()
	var old []*Upload
	for _, u := range l.uploads {
		last := u.Started
		if fi, err := os.Stat(l.uploadPath(u.ID, ".part")); err == nil && fi.ModTime().After(last) {
			last = fi.ModTime()
		}
		if now.Sub(last) > uploadDays*24*time.Hour {
			old = append(old, u)
		}
	}
	l.mu.Unlock()
	for _, u := range old {
		log.Printf("Forgetting an upload nobody finished: %s", u.ID)
		l.CancelUpload(u)
	}
}

func sizeText(n int64) string {
	if n >= 1e9 {
		return fmt.Sprintf("%.1f GB", float64(n)/1e9)
	}
	return fmt.Sprintf("%d MB", max(0, n/1e6))
}
