package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ---- chapters

// Chapter is a named moment of a video.
type Chapter struct {
	At    float64 `json:"at"`
	Title string  `json:"title"`
}

func (s *Server) chapters(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.mine(r, p)
	if err != nil {
		return err
	}
	var in struct{ Chapters []Chapter }
	if err := read(w, r, &in); err != nil {
		return err
	}
	return s.change(w, p, v.ID, func(v *Video) error {
		if v.Result == nil {
			return errors.New("the video has to be ready first")
		}
		if len(in.Chapters) > 200 {
			return errors.New("that's too many chapters")
		}
		var out []Chapter
		for _, c := range in.Chapters {
			c.Title = strings.TrimSpace(clip(c.Title, 100))
			if c.Title == "" {
				return errors.New("give every chapter a name")
			}
			if c.At < 0 || c.At > v.Result.Duration {
				return errors.New("choose a moment in the video")
			}
			out = append(out, c)
		}
		slices.SortStableFunc(out, func(a, b Chapter) int { return int(a.At*1000) - int(b.At*1000) })
		v.Chapters = out
		return nil
	})
}

// moveChapters fits them to a video whose start was moved. One that began before it, but goes on in it, stays.
func moveChapters(list []Chapter, by, length float64) []Chapter {
	var out []Chapter
	for i, c := range list {
		c.At += by
		if c.At < 0 && (i+1 == len(list) || list[i+1].At+by > 0) {
			c.At = 0
		}
		if c.At >= 0 && c.At < length {
			out = append(out, c)
		}
	}
	return out
}

// ---- highlights: clips of several videos joined into a new one

// Clip is a part of a video.
type Clip struct {
	Video string  `json:"video"`
	From  float64 `json:"from"`
	To    float64 `json:"to"`
}

func (s *Server) join(w http.ResponseWriter, r *http.Request, p Person) error {
	var in struct {
		Title   string
		Clips   []Clip
		Private bool
		Only    []string
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	title := strings.TrimSpace(clip(in.Title, 200))
	switch {
	case title == "":
		return errors.New("give it a title")
	case len(in.Clips) == 0:
		return errors.New("add a clip first")
	case len(in.Clips) > 100:
		return errors.New("that's too many clips: 100 is the most")
	}
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	total, short, wide, hidden := 0.0, 0, false, false
	for i := range in.Clips {
		c := &in.Clips[i]
		v := l.videos[c.Video]
		if v == nil || v.Deleted != nil || v.Result == nil || !v.seenBy(p) {
			return errors.New("one of the videos isn't here any more")
		}
		// What isn't for everyone can only be passed on by whoever decides who sees it.
		if (v.Private || len(v.Only) > 0) && !v.manages(p) {
			return problem{http.StatusForbidden, "“" + v.Title + "” isn't for everyone, so only " + v.OwnerName + " can use it in highlights"}
		}
		if c.To = min(c.To, v.Result.Duration); c.From < 0 || c.To-c.From < 0.5 {
			return errors.New("every clip needs at least half a second")
		}
		hidden = hidden || v.Hidden // what it's made from decides
		total += c.To - c.From
		short = max(short, min(v.Result.Width, v.Result.Height))
		wide = wide || v.Result.Width >= v.Result.Height
	}
	if total > 3*3600 {
		return errors.New("that's more than three hours: leave some clips out")
	}
	only := l.known(in.Only)
	if len(in.Only) > 0 && len(only) == 0 {
		return errNobody
	}
	if freeSpace(l.dir) < l.minFree+int64(total*3e6) {
		return errors.New("there isn't enough room on the drive to make it")
	}
	width, height := 1280, 720
	if short >= 1080 {
		width, height = 1920, 1080
	}
	if !wide {
		width, height = height, width
	}
	v := &Video{ID: newID(), Title: title, Owner: p.Name, OwnerName: p.Shown, File: "highlights.mp4", Added: time.Now(), Private: in.Private, Only: only, Hidden: hidden, Clips: in.Clips, One: s.lib.oneSize(nil),
		Plan: &Plan{Mode: "full", Video: "H.264", Audio: "AAC", Width: width, Height: height, Why: fmt.Sprintf("Joined from %d clips.", len(in.Clips))}}
	if err := os.Mkdir(filepath.Join(l.dir, "videos", v.ID), 0o750); err != nil {
		return err
	}
	l.videos[v.ID] = v
	l.enqueue(v)
	l.changed(v)
	c := l.view(v)
	reply(w, http.StatusCreated, c.viewFor(p))
	return nil
}

func clipsLength(clips []Clip) (n float64) {
	for _, c := range clips {
		n += c.To - c.From
	}
	return n
}

// joinClips makes dst: each clip first becomes a file of the same kind, one at a time so that many take no more memory
// than one, then they're put after each other.
func (l *Library) joinClips(ctx context.Context, clips []Clip, p *Plan, dst string, tell func(Progress)) error {
	dir := dst + "-clips"
	_ = os.RemoveAll(dir)
	if err := os.Mkdir(dir, 0o750); err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	total, done := clipsLength(clips), 0.0
	var list strings.Builder
	for i, c := range clips {
		v, ok := l.Get(c.Video)
		if !ok || v.Deleted != nil || v.Result == nil {
			return errors.New("one of the videos it's made from isn't here any more")
		}
		name, length := fmt.Sprintf("%03d.mov", i), c.To-c.From
		secs := strconv.FormatFloat(length, 'f', 3, 64)
		args := []string{"-hide_banner", "-nostdin", "-y", "-v", "error", "-progress", "pipe:1", "-nostats", "-ss", strconv.FormatFloat(c.From, 'f', 3, 64), "-t", secs}
		args = append(args, inputArgs(l.path(v.ID, "video.mp4"))...)
		sound := "[0:a:0]aresample=48000,aformat=sample_fmts=s16:channel_layouts=stereo,apad"
		if v.Result.Audio == "" {
			sound = "anullsrc=r=48000:cl=stereo,aformat=sample_fmts=s16"
		}
		// Smaller or upright pictures get black at the sides; picture and sound are made exactly as long as each other.
		args = append(args, "-filter_complex", fmt.Sprintf("[0:v:0]scale=%d:%d:force_original_aspect_ratio=decrease:force_divisible_by=2:flags=lanczos,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,setsar=1,fps=30,format=yuv420p,tpad=stop=-1:stop_mode=clone,trim=0:%s,setpts=PTS-STARTPTS[v];%s,atrim=0:%s,asetpts=PTS-STARTPTS[a]",
			p.Width, p.Height, p.Width, p.Height, secs, sound, secs), "-map", "[v]", "-map", "[a]", "-map_metadata", "-1",
			"-c:v", "libx264", "-preset", "fast", "-crf", "20", "-profile:v", "high", "-force_key_frames", "expr:gte(t,n_forced*2)", "-video_track_timescale", "30000", "-threads", strconv.Itoa(l.threads),
			"-c:a", "pcm_s16le", "-t", secs, "-f", "mov", "file:"+filepath.Join(dir, name))
		if err := run(ctx, args, length, func(q Progress) {
			q.Percent = min(99, (done+length*q.Percent/100)*100/total)
			if q.Left = 0; q.Speed > 0 {
				q.Left = total * (100 - q.Percent) / 100 / q.Speed
			}
			tell(q)
		}); err != nil {
			return err
		}
		done += length
		fmt.Fprintf(&list, "file '%s'\n", name)
	}
	names := filepath.Join(dir, "list.txt")
	if err := os.WriteFile(names, []byte(list.String()), 0o640); err != nil {
		return err
	}
	return run(ctx, []string{"-hide_banner", "-nostdin", "-y", "-v", "error", "-progress", "pipe:1", "-nostats", "-protocol_whitelist", "file,pipe", "-f", "concat", "-safe", "1", "-i", names,
		"-map", "0:v:0", "-map", "0:a:0", "-c:v", "copy", "-c:a", "aac", "-b:a", "192k", "-movflags", "+faststart", "-f", "mp4", "file:" + dst}, 0, func(Progress) {})
}
