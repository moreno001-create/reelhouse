package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Streams is a video in several qualities, for players that change between them as the connection does (HLS). It's made
// from video.mp4 after that's ready, so the video can be watched meanwhile. Its files are in the video's "hls" folder:
// master.m3u8 lists the qualities, each of which has a list (0.m3u8) and one file (0.mp4) that players read in pieces.
type Streams struct {
	Status    string    `json:"status"` // queued, making, ready, failed, or none (it needs no other quality, or they were removed)
	Error     string    `json:"error,omitempty"`
	Version   string    `json:"version,omitempty"` // part of the files' address, so a browser never mixes old and new ones
	Qualities []Quality `json:"qualities,omitempty"`
	Size      int64     `json:"size,omitempty"`
	Took      float64   `json:"took,omitempty"`
	Progress  *Progress `json:"progress,omitempty"` // while they're made
}

type Quality struct {
	File    string `json:"file"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Bitrate int64  `json:"bitrate"` // the average, 0 while it's being made
	Size    int64  `json:"size"`

	line string // its line in the master list
	max  int64  // the most bits a second to use, 0 for the copied one
}

const (
	Making = "making"
	None   = "none"
)

// ladder decides which qualities to make: the video as it is, then smaller ones, each with clearly less data.
func ladder(in *Info) []Quality {
	out := []Quality{{Width: in.Width, Height: in.Height}}
	short, rate := min(in.Width, in.Height), in.Bitrate
	for _, r := range []struct {
		short int
		rate  int64
	}{{1080, 5_500_000}, {720, 2_800_000}, {480, 1_200_000}} {
		if r.short >= short {
			continue
		}
		next := min(r.rate, rate*6/10)
		if next < 300_000 {
			break
		}
		rate = next
		out = append(out, Quality{Width: in.Width * r.short / short / 2 * 2, Height: in.Height * r.short / short / 2 * 2, max: next})
	}
	return out
}

func streamArgs(in *Info, qs []Quality, src, dir string, threads int) []string {
	args := append([]string{"-hide_banner", "-nostdin", "-y", "-v", "error", "-progress", "pipe:1", "-nostats"}, inputArgs(src)...)
	video := "0:" + strconv.Itoa(in.videoIndex)
	split := fmt.Sprintf("[%s]split=%d", video, len(qs)-1)
	var scale strings.Builder
	for i, q := range qs[1:] {
		split += fmt.Sprintf("[s%d]", i)
		fmt.Fprintf(&scale, ";[s%d]scale=%d:%d:flags=bicubic,setsar=1,format=yuv420p[v%d]", i, q.Width, q.Height, i)
	}
	args = append(args, "-filter_complex", split+scale.String())
	sound := func() {
		if in.audioIndex >= 0 {
			args = append(args, "-map", "0:"+strconv.Itoa(in.audioIndex))
		}
	}
	args = append(args, "-map", video)
	sound()
	streams := make([]string, len(qs))
	for i := range qs {
		if i > 0 {
			args = append(args, "-map", fmt.Sprintf("[v%d]", i-1))
			sound()
		}
		streams[i] = fmt.Sprintf("v:%d", i)
		if in.audioIndex >= 0 {
			streams[i] += fmt.Sprintf(",a:%d", i)
		}
	}
	args = append(args, "-map_metadata", "-1", "-map_chapters", "-1", "-c:v:0", "copy")
	for i, q := range qs[1:] {
		n := strconv.Itoa(i + 1)
		// Its pieces start where the copied one's do (force_key_frames source), so a player can change at any of them.
		args = append(args, "-c:v:"+n, "libx264", "-preset:v:"+n, "veryfast", "-crf:v:"+n, "21", "-maxrate:v:"+n, strconv.FormatInt(q.max, 10), "-bufsize:v:"+n, strconv.FormatInt(q.max*2, 10),
			"-profile:v:"+n, "high", "-g:v:"+n, "9999", "-sc_threshold:v:"+n, "0", "-force_key_frames:v:"+n, "source", "-threads:v:"+n, strconv.Itoa(threads))
	}
	return append(args, hlsArgs(in, streams, dir)...)
}

// hlsArgs are the end of ffmpeg's: the sound, and the pieces.
func hlsArgs(in *Info, streams []string, dir string) []string {
	var args []string
	if in.audioIndex >= 0 {
		if in.audioCodec == "aac" {
			args = append(args, "-c:a", "copy")
		} else {
			args = append(args, "-c:a", "aac", "-b:a", "160k", "-ac", strconv.Itoa(min(2, in.Channels)))
		}
	}
	return append(args, "-max_muxing_queue_size", "4096", "-f", "hls", "-hls_time", "4", "-hls_playlist_type", "vod", "-hls_segment_type", "fmp4",
		"-hls_flags", "single_file+independent_segments", "-var_stream_map", strings.Join(streams, " "), "-master_pl_name", "master.m3u8",
		"-hls_segment_filename", filepath.Join(dir, "%v.mp4"), filepath.Join(dir, "%v.m3u8"))
}

var (
	bandwidthRe = regexp.MustCompile(`[:,]BANDWIDTH=\d`)
	pieceRe     = regexp.MustCompile(`^#EXTINF:([\d.]+)`)
)

// finishStreams reads what ffmpeg made: each quality's size and data rate, and puts a middle one first in the master
// list, as players start with the first.
func finishStreams(dir string, qs []Quality) ([]Quality, error) {
	master := filepath.Join(dir, "master.m3u8")
	b, err := os.ReadFile(master)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(b), "\n")
	for i, l := range lines {
		if !strings.HasPrefix(l, "#EXT-X-STREAM-INF:") || i+1 >= len(lines) {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(lines[i+1]), ".m3u8"))
		if err != nil || n < 0 || n >= len(qs) {
			return nil, errors.New("the list of qualities can't be read")
		}
		q := &qs[n]
		q.File, q.line = strconv.Itoa(n)+".m3u8", l
		fi, err := os.Stat(filepath.Join(dir, strconv.Itoa(n)+".mp4"))
		if err != nil {
			return nil, err
		}
		list, err := os.ReadFile(filepath.Join(dir, q.File))
		if err != nil {
			return nil, err
		}
		if !strings.Contains(string(list), "#EXT-X-ENDLIST") {
			return nil, errors.New("the list of pieces isn't complete")
		}
		var length float64
		for _, l := range strings.Split(string(list), "\n") {
			if m := pieceRe.FindStringSubmatch(l); m != nil {
				length += number(m[1])
			}
		}
		if q.Size = fi.Size(); length > 0 {
			q.Bitrate = int64(float64(q.Size) * 8 / length)
		}
		if !bandwidthRe.MatchString(l) {
			return nil, errors.New("the list of qualities has no data rates")
		}
	}
	order := make([]int, len(qs))
	for i, q := range qs {
		if q.line == "" {
			return nil, errors.New("a quality is missing")
		}
		order[i] = i
	}
	// 720p (or the nearest below) first: good enough to begin with, on most connections.
	first := len(qs) - 1
	for i, q := range slices.Backward(qs) {
		if min(q.Width, q.Height) <= 720 {
			first = i
		}
	}
	order = append([]int{first}, slices.DeleteFunc(order, func(i int) bool { return i == first })...)
	out := "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-INDEPENDENT-SEGMENTS\n"
	for _, i := range order {
		out += strings.TrimSpace(qs[i].line) + "\n" + qs[i].File + "\n"
	}
	return qs, os.WriteFile(master, []byte(out), 0o640)
}

// wantStreams queues the making of a video's qualities, if it's to have them (called with the lock held).
func (l *Library) wantStreams(v *Video) {
	l.dropStreams(v)
	if v.One {
		v.Streams = &Streams{Status: None}
		return
	}
	v.Streams = &Streams{Status: Queued}
	l.streamQueue = append(l.streamQueue, v.ID)
	select {
	case l.streamWake <- struct{}{}:
	default:
	}
}

// dropStreams stops making a video's qualities, and forgets the ones there are (called with the lock held).
func (l *Library) dropStreams(v *Video) {
	l.pauseStreams(v.ID)
	if v.Streams != nil {
		_ = os.RemoveAll(l.path(v.ID, "hls"))
		old, _ := filepath.Glob(l.path(v.ID, "small-*.mp4"))
		for _, f := range old {
			_ = os.Remove(f)
		}
		v.Streams = nil
	}
}

func (l *Library) pauseStreams(id string) {
	l.streamQueue = slices.DeleteFunc(l.streamQueue, func(x string) bool { return x == id })
	if job := l.streaming; job != nil && job.id == id {
		job.stop()
		l.streaming = nil // what it still says no longer counts
	}
}

type streamJob struct {
	id   string
	stop context.CancelFunc
}

// RunStreams makes the qualities of the videos that are ready, one video at a time, next to the conversions.
func (l *Library) RunStreams(ctx context.Context) {
	old, _ := filepath.Glob(filepath.Join(l.dir, "videos", "*", "hls-*")) // half made when the program was cut off
	for _, d := range old {
		_ = os.RemoveAll(d)
	}
	l.mu.Lock()
	var again []*Video
	for _, v := range l.videos {
		if v.Status == Ready && v.Deleted == nil && (v.Streams == nil || v.Streams.Status == Queued || v.Streams.Status == Making) {
			again = append(again, v)
		}
	}
	slices.SortFunc(again, func(a, b *Video) int { return b.Added.Compare(a.Added) })
	for _, v := range again {
		l.wantStreams(v)
	}
	l.mu.Unlock()
	for {
		l.mu.Lock()
		id := ""
		if len(l.streamQueue) > 0 && !l.resting() {
			id = l.streamQueue[0]
			l.streamQueue = l.streamQueue[1:]
		}
		l.mu.Unlock()
		if id != "" {
			l.makeStreams(ctx, id)
			if ctx.Err() != nil {
				return
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-l.streamWake:
		case <-time.After(restLook):
		}
	}
}

func (l *Library) makeStreams(ctx context.Context, id string) {
	ctx2, stop := context.WithCancel(ctx)
	defer stop()
	job := &streamJob{id: id, stop: stop}
	l.mu.Lock()
	v := l.videos[id]
	if v == nil || v.Deleted != nil || v.Result == nil || v.Streams == nil || v.Streams.Status != Queued {
		l.mu.Unlock()
		return
	}
	l.streaming = job
	v.Streams = &Streams{Status: Making, Progress: &Progress{}}
	l.changed(v)
	l.mu.Unlock()

	began := time.Now()
	version := newID()
	part := l.path(id, "hls-"+version)
	src := l.path(id, "video.mp4")
	var qs []Quality
	err := func() error {
		in, err := probe(ctx2, src, "video.mp4")
		if err != nil {
			return err
		}
		if qs = ladder(in); len(qs) < 2 {
			return nil // small already
		}
		if free := freeSpace(l.dir); free < l.minFree+in.Size*2 {
			return errors.New("there isn't enough room on the drive for more qualities")
		}
		if err := os.Mkdir(part, 0o750); err != nil {
			return err
		}
		l.mu.Lock()
		if l.streaming == job {
			l.videos[id].Streams = &Streams{Status: Making, Qualities: qs, Progress: &Progress{}}
			l.changed(l.videos[id])
		}
		l.mu.Unlock()
		var last time.Time
		if err := l.makeQualities(ctx2, in, qs, id, part, func(p Progress) {
			if time.Since(last) < 400*time.Millisecond && p.Percent < 100 {
				return
			}
			last = time.Now()
			l.mu.Lock()
			defer l.mu.Unlock()
			if l.streaming == job {
				s := *l.videos[id].Streams // the pages may be reading the old one
				s.Progress = &p
				l.videos[id].Streams = &s
				l.tellProgress("streams", l.videos[id], p)
			}
		}); err != nil {
			return err
		}
		qs, err = finishStreams(part, slices.Clone(qs))
		return err
	}()

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.streaming != job { // stopped: whoever did that already said what happens next
		_ = os.RemoveAll(part)
		return
	}
	l.streaming = nil
	v = l.videos[id]
	s := &Streams{Status: Ready, Version: version, Qualities: qs, Took: time.Since(began).Seconds()}
	if err == nil && len(qs) > 1 {
		_ = os.RemoveAll(l.path(id, "hls"))
		err = os.Rename(part, l.path(id, "hls"))
	}
	switch {
	case ctx.Err() != nil: // the program is stopping: made again after it starts
		s = &Streams{Status: Queued}
	case err != nil:
		log.Printf("%s (%s): no more qualities: %v", v.name(), id, err)
		s = &Streams{Status: Failed, Error: sentence(err)}
	case len(qs) < 2:
		s = &Streams{Status: None}
	default:
		for _, q := range qs {
			s.Size += q.Size
		}
	}
	if s.Status != Ready {
		_ = os.RemoveAll(part)
	}
	v.Streams = s
	l.changed(v)
}

var streamFileRe = regexp.MustCompile(`^(?:master\.m3u8|\d\.(?:m3u8|mp4))$`)

func (s *Server) stream(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.watchable(r, p)
	if err != nil {
		return err
	}
	return s.streamFile(w, r, v, v.cached("private, max-age=86400")) // its address changes when it does
}

// makeQualities makes them (again); removeQualities stops that, or deletes them to free their space.
func (s *Server) makeQualities(id string) (Video, error) {
	return s.lib.Change(id, func(v *Video) error {
		if v.Status != Ready || v.Deleted != nil {
			return errors.New("the video has to be ready first")
		}
		v.One = false
		s.lib.wantStreams(v)
		return nil
	})
}

func (s *Server) removeQualities(id string) (Video, error) {
	return s.lib.Change(id, func(v *Video) error {
		s.lib.dropStreams(v)
		v.One = true // also after it's converted or trimmed again
		v.Streams = &Streams{Status: None}
		return nil
	})
}

// oneSize says whether a new video gets no smaller copies: as asked, else as admins chose for the site.
func (l *Library) oneSize(asked *bool) bool {
	if asked != nil {
		return *asked
	}
	l.setMu.Lock()
	defer l.setMu.Unlock()
	return l.settings.One
}

func (s *Server) setSizes(w http.ResponseWriter, r *http.Request, p Person) error {
	if !p.Admin {
		return problem{http.StatusForbidden, "only admins can choose this for the site"}
	}
	var in struct{ One *bool }
	if err := read(w, r, &in); err != nil {
		return err
	}
	if in.One == nil {
		return errors.New("say whether videos get one size")
	}
	l := s.lib
	l.setMu.Lock()
	defer l.setMu.Unlock()
	before := l.settings.One
	l.settings.One = *in.One
	if err := l.saveSettings(); err != nil {
		l.settings.One = before
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
