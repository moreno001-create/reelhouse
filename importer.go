package main

import (
	"cmp"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Admins can put many videos at once in the import folder (inside the data folder) and add them from there: they're
// moved, not copied.

type waitingFile struct {
	Path string `json:"path"` // in the import folder, with /
	Size int64  `json:"size"`
	Twin string `json:"twin,omitempty"` // the title of a video made from the same file
	Gone bool   `json:"gone,omitempty"` // that one is in the trash, or couldn't be converted
	Copy string `json:"copy,omitempty"` // the same file, earlier in this list
	Busy bool   `json:"busy"`           // changed a moment ago: it may still be being copied
}

var videoFiles = []string{".mp4", ".m4v", ".mov", ".mkv", ".webm", ".avi", ".mts", ".m2ts", ".ts", ".mpg", ".mpeg", ".wmv", ".flv", ".mxf", ".vob", ".3gp", ".ogv", ".dv"}

func (l *Library) waiting() []waitingFile {
	out := []waitingFile{}
	root := filepath.Join(l.dir, "import")
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p != root && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		// Only files themselves: a link could lead out of the folder.
		if !d.Type().IsRegular() || !slices.Contains(videoFiles, strings.ToLower(filepath.Ext(p))) {
			return nil
		}
		fi, err := d.Info()
		rel, rerr := filepath.Rel(root, p)
		if err != nil || rerr != nil || fi.Size() == 0 || len(out) >= 2000 {
			return nil
		}
		out = append(out, waitingFile{Path: filepath.ToSlash(rel), Size: fi.Size(), Busy: time.Since(fi.ModTime()) < 20*time.Second})
		return nil
	})
	return out
}

func adminOnly(p Person) error {
	if !p.Admin {
		return problem{http.StatusForbidden, "only admins can add videos from the server's folder"}
	}
	return nil
}

func (s *Server) importList(w http.ResponseWriter, _ *http.Request, p Person) error {
	if err := adminOnly(p); err != nil {
		return err
	}
	l, files := s.lib, s.lib.waiting()
	sizes, first := map[int64]int{}, map[string]string{}
	for _, f := range files {
		sizes[f.Size]++
	}
	l.mu.Lock()
	for _, v := range l.videos {
		if v.Source != nil {
			sizes[v.Source.Size]++
		}
	}
	l.mu.Unlock()
	for i := range files {
		f := &files[i]
		if f.Busy || sizes[f.Size] < 2 { // only files of the same size are worth reading
			continue
		}
		print := fingerprint(l.importPath(f.Path))
		l.mu.Lock()
		if v := l.twin(p, path.Base(f.Path), f.Size, print); v != nil {
			f.Twin, f.Gone = v.Title, !v.here()
		}
		l.mu.Unlock()
		if print != "" {
			if f.Copy = first[print]; f.Copy == "" {
				first[print] = f.Path
			}
		}
	}
	reply(w, http.StatusOK, map[string]any{"files": files, "folder": cmp.Or(os.Getenv("REELHOUSE_IMPORT_SHOWN"), "import, in Reelhouse's data folder")})
	return nil
}

func (l *Library) importPath(name string) string {
	return filepath.Join(l.dir, "import", filepath.FromSlash(name))
}

func (s *Server) importFiles(w http.ResponseWriter, r *http.Request, p Person) error {
	if err := adminOnly(p); err != nil {
		return err
	}
	var in struct {
		Upload
		One    *bool `json:"one"` // not said: as the site does
		Files  []string
		Albums bool // a folder's videos go in an album with its name
	}
	if err := readBig(w, r, &in); err != nil {
		return err
	}
	if !slices.Contains(sizesAllowed, in.MaxShort) {
		return errors.New("choose one of the listed sizes")
	}
	if in.Hidden && !p.Open {
		return errLocked
	}
	l, added, skipped, one := s.lib, 0, 0, s.lib.oneSize(in.One)
	var trouble error
	for _, f := range l.waiting() { // only what's really there, whatever was asked for
		if !slices.Contains(in.Files, f.Path) || f.Busy {
			continue
		}
		name, full := path.Base(f.Path), l.importPath(f.Path)
		print := fingerprint(full)
		if in.Skip { // the ones added a moment ago count too, so of two copies one gets in
			l.mu.Lock()
			twin := l.double(p, name, f.Size, print)
			l.mu.Unlock()
			if twin != nil {
				skipped++ // it stays in the folder
				continue
			}
		}
		v := &Video{ID: newID(), Title: clip(titleFrom(name), 200), Owner: p.Name, OwnerName: p.Shown, File: name, Added: time.Now(), Status: Checking,
			MaxShort: in.MaxShort, One: one, KeepSource: in.KeepSource, KeepOriginal: in.KeepOriginal, Private: in.Private, Hidden: in.Hidden, HasSource: true}
		if err := os.Mkdir(filepath.Join(l.dir, "videos", v.ID), 0o750); err != nil {
			return err
		}
		v.Print = print
		if err := os.Rename(full, l.path(v.ID, "source")); err != nil {
			_ = os.Remove(filepath.Join(l.dir, "videos", v.ID))
			log.Printf("Adding %s: %v", f.Path, err)
			trouble = errors.New("the server may not move " + name)
			continue
		}
		added++
		l.mu.Lock()
		v.Only = l.known(in.Only)
		l.add(v)
		if folder := path.Dir(f.Path); in.Albums && !in.Hidden && folder != "." {
			title := clip(path.Base(folder), 200)
			var album *Album
			for _, a := range l.albums {
				if a.Owner == p.Name && a.Title == title {
					album = a
				}
			}
			if album == nil {
				album = l.newAlbum(title, p)
			}
			l.addTo(album, v.ID)
			l.saveAlbums()
			l.tellAlbum(album)
		}
		l.mu.Unlock()
	}
	if added == 0 && trouble != nil {
		return trouble
	}
	l.tidyImport()
	reply(w, http.StatusOK, map[string]any{"added": added, "skipped": skipped})
	return nil
}

// tidyImport removes the folders that are empty now.
func (l *Library) tidyImport() {
	root := filepath.Join(l.dir, "import")
	var dirs []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && p != root {
			dirs = append(dirs, p)
		}
		return nil
	})
	for _, d := range slices.Backward(dirs) {
		if e, err := os.ReadDir(d); err == nil && !slices.ContainsFunc(e, func(x fs.DirEntry) bool { return x.Name() != ".DS_Store" }) {
			_ = os.Remove(filepath.Join(d, ".DS_Store"))
			_ = os.Remove(d)
		}
	}
}
