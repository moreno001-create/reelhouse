package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Live: a browser films (a camera, or its screen) and sends what it records in pieces of a second. ffmpeg makes them
// into a short, moving list that players read (HLS), about ten seconds behind. When it's to be kept, the pieces are also
// written to one file, which becomes an ordinary video with the same id when the stream ends.
type Live struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Owner   string    `json:"owner"`
	Shown   string    `json:"ownerName"`
	Private bool      `json:"private"`
	Only    []string  `json:"only,omitempty"`
	Record  bool      `json:"record"`
	Began   time.Time `json:"began"`
	Ready   bool      `json:"ready"`             // there's something to see
	Width   int       `json:"width"`             // of the picture as it's sent out
	Height  int       `json:"height"`            //
	Trouble string    `json:"trouble,omitempty"` // it can't be shown (it may still be recorded)
	OBS     bool      `json:"obs,omitempty"`     // it comes from OBS

	plan         *livePlan // from OBS; what's below is guarded by feed
	from         net.Conn
	at           int64 // how far it is, in milliseconds
	vhead, ahead []byte
	watching     int  // with the library's lock
	on           bool // OBS is connected (with the library's lock)

	feed    sync.Mutex // one piece at a time; guards what's below
	next    int
	file    *os.File
	pipe    *os.File // to ffmpeg, nil when that stopped
	closed  bool
	last    time.Time            // the last piece (with the library's lock)
	viewers map[string]time.Time // when each last asked for the list (with the library's lock)
	stop    context.CancelFunc
	done    chan struct{} // ffmpeg ended
}

const (
	maxLives  = 3
	maxPiece  = 32 << 20
	liveShort = 1080 // the most of the picture's short side
)

// liveQuiet is how long a stream waits for its next piece (a phone between two networks) before it's ended.
var liveQuiet = 90 * time.Second

var errNoLive = problem{http.StatusNotFound, "that live stream has ended"}

func (l *Library) livePath(id, file string) string { return filepath.Join(l.dir, "live", id, file) }

// as is the stream as a video, for the rules on who may see one.
func (x *Live) as() *Video {
	return &Video{ID: x.ID, Title: x.Title, Owner: x.Owner, OwnerName: x.Shown, Private: x.Private, Only: x.Only, Result: &Info{}}
}

// liveFor is what someone gets to know about a stream, nil for nothing (called with the lock held).
func (l *Library) liveFor(x *Live, p Person) any {
	v := x.as()
	if !v.seenBy(p) || !x.Ready && !v.manages(p) {
		return nil
	}
	out := map[string]any{"id": x.ID, "title": x.Title, "began": x.Began, "ready": x.Ready, "width": x.Width, "height": x.Height}
	if !p.Guest {
		out["owner"], out["ownerName"], out["record"], out["trouble"] = x.Owner, x.Shown, x.Record, x.Trouble
		out["obs"] = x.OBS
		if x.OBS && p.Name == x.Owner {
			out["watching"] = x.watching
		}
	}
	return out
}

func (l *Library) livesFor(p Person) []any {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []any{}
	for _, x := range l.lives {
		if y := l.liveFor(x, p); y != nil {
			out = append(out, y)
		}
	}
	return out
}

func (l *Library) tellLive(x *Live) {
	l.events.SendEach("live", func(p Person) any { return l.liveFor(x, p) }, nil)
}

func liveArgs(width, height int, dir string) []string {
	return []string{"-hide_banner", "-nostdin", "-y", "-v", "error", "-protocol_whitelist", "pipe", "-format_whitelist", "matroska,webm,mov,mp4,m4a,3gp,3g2,mj2", "-probesize", "2M", "-analyzeduration", "2M", "-fflags", "+genpts+discardcorrupt", "-i", "pipe:0",
		"-map", "0:v:0", "-map", "0:a:0?", "-map_metadata", "-1",
		// A phone that's turned changes the picture's shape halfway: it's fitted in the one it began with.
		"-vf", fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease:force_divisible_by=2,pad=%d:%d:-1:-1,setsar=1,fps=30,format=yuv420p", width, height, width, height),
		"-c:v", "libx264", "-preset", "veryfast", "-tune", "zerolatency", "-crf", "22", "-maxrate", "5M", "-bufsize", "10M", "-force_key_frames", "expr:gte(t,n_forced*2)",
		"-c:a", "aac", "-b:a", "128k", "-ac", "2", "-ar", "48000", "-af", "aresample=async=1000",
		"-f", "hls", "-hls_time", "2", "-hls_list_size", "15", "-hls_delete_threshold", "5", "-hls_flags", "delete_segments+independent_segments+temp_file",
		"-hls_segment_type", "fmp4", "-hls_fmp4_init_filename", "init.mp4", "-hls_segment_filename", filepath.Join(dir, "p%05d.m4s"), filepath.Join(dir, "index.m3u8")}
}

// liveSize is what a picture is sent out as: no larger than 1080p, whichever way it's held.
func liveSize(w, h int) (int, int) {
	if w < 64 || h < 64 || w > 8192 || h > 8192 {
		return 1280, 720
	}
	if short := min(w, h); short > liveShort {
		w, h = w*liveShort/short, h*liveShort/short
	}
	if long := max(w, h); long > 2560 { // a very wide screen
		w, h = w*2560/long, h*2560/long
	}
	return w / 2 * 2, h / 2 * 2
}

func (s *Server) goLive(w http.ResponseWriter, r *http.Request, p Person) error {
	var in struct {
		Title         string
		Record        bool
		Private       bool
		Only          []string
		Width, Height int
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	l := s.lib
	l.mu.Lock()
	only := l.known(in.Only)
	l.mu.Unlock()
	if len(in.Only) > 0 && len(only) == 0 {
		return errNobody
	}
	x := newLive(p, strings.TrimSpace(clip(in.Title, 200)), in.Record, in.Private, only)
	x.Width, x.Height = liveSize(in.Width, in.Height)
	if err := l.beginLive(x); err != nil {
		return err
	}
	reply(w, http.StatusCreated, map[string]any{"id": x.ID})
	return nil
}

func newLive(p Person, title string, record, private bool, only []string) *Live {
	x := &Live{ID: newID(), Title: title, Owner: p.Name, Shown: p.Shown, Private: private, Only: only, Record: record, Began: time.Now(),
		last: time.Now(), viewers: map[string]time.Time{}, done: make(chan struct{})}
	if x.Title == "" {
		x.Title = p.Shown + " live"
	}
	return x
}

func (l *Library) beginLive(x *Live) error {
	if freeSpace(l.dir) < l.minFree+1<<30 {
		return errors.New("there isn't enough room on the drive for a live stream")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.lives) >= maxLives {
		return fmt.Errorf("%d live streams are on already: wait until one ends", maxLives)
	}
	dir := l.livePath(x.ID, "")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	if err := l.startLive(x, dir); err != nil {
		if x.file != nil {
			x.file.Close()
		}
		_ = os.RemoveAll(dir)
		return err
	}
	l.lives[x.ID] = x
	go l.minding(x)
	l.tellLive(x)
	return nil
}

// livePlan is how a stream that isn't filmed by a browser is shown.
type livePlan struct {
	whole         bool   // the picture is passed on as it is
	name          string // hvc1 or av01, empty for H.264
	both          bool   // with a smaller one next to it
	sound         bool   // AAC; other kinds are left out
	width, height int    // of the picture that's made
	codec         string
	rate          int // bits a second, as OBS says
	fps           float64
}

func (p *livePlan) args(dir string) []string {
	out := []string{"-hide_banner", "-nostdin", "-y", "-v", "error", "-protocol_whitelist", "pipe", "-format_whitelist", "flv", "-f", "flv", "-probesize", "10M", "-analyzeduration", "1M", "-i", "pipe:0", "-map_metadata", "-1"}
	made := []string{fmt.Sprintf("scale=%d:%d,setsar=1,format=yuv420p", p.width, p.height), "libx264", "veryfast", "zerolatency", "21", "8M", "16M", "source"}
	picture := func(n string) {
		for i, name := range []string{"-filter:v:", "-c:v:", "-preset:v:", "-tune:v:", "-crf:v:", "-maxrate:v:", "-bufsize:v:", "-force_key_frames:v:"} {
			out = append(out, name+n, made[i])
		}
		out = append(out, "-profile:v:"+n, "high")
	}
	streams := 1
	if p.both {
		streams = 2
	}
	for range streams {
		out = append(out, "-map", "0:v:0")
		if p.sound {
			out = append(out, "-map", "0:a:0")
		}
	}
	if p.whole {
		out = append(out, "-c:v:0", "copy")
		if p.name != "" {
			out = append(out, "-tag:v:0", p.name)
		}
		if p.both {
			picture("1")
		}
	} else {
		picture("0")
	}
	// A new piece begins with each whole picture that's at least a second after the one before.
	// The sound is AAC already. (Don't put aresample=async on it: with two sizes ffmpeg 9 can hang on that.)
	out = append(out, "-c:a", "copy", "-f", "hls", "-hls_time", "1", "-hls_list_size", "20", "-hls_delete_threshold", "8", "-hls_flags", "delete_segments+independent_segments+temp_file", "-hls_segment_type", "fmp4")
	if !p.both {
		return append(out, "-hls_fmp4_init_filename", "init.mp4", "-hls_segment_filename", filepath.Join(dir, "p%05d.m4s"), filepath.Join(dir, "index.m3u8"))
	}
	of := "v:0 v:1"
	if p.sound {
		of = "v:0,a:0 v:1,a:1"
	}
	return append(out, "-var_stream_map", of, "-hls_fmp4_init_filename", "init_%v.mp4", "-hls_segment_filename", filepath.Join(dir, "p%v_%05d.m4s"), filepath.Join(dir, "s%v.m3u8"))
}

// list names both sizes, once they're there.
func (p *livePlan) list(x *Live, dir string) {
	for _, f := range []string{"s0.m3u8", "s1.m3u8"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			return
		}
	}
	sound, rate := "", p.rate
	if p.sound {
		sound = ",mp4a.40.2"
	}
	if rate < 1_000_000 {
		rate = 40_000_000
	}
	b := fmt.Sprintf("#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-INDEPENDENT-SEGMENTS\n#EXT-X-STREAM-INF:BANDWIDTH=%d,RESOLUTION=%dx%d,CODECS=\"%s%s\"\ns0.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=%d,RESOLUTION=%dx%d,CODECS=\"avc1.64002A%s\"\ns1.m3u8\n",
		rate*5/4, x.Width, x.Height, p.codec, sound, min(8_800_000, rate*3/4), p.width, p.height, sound)
	tmp := filepath.Join(dir, "index.new")
	if err := os.WriteFile(tmp, []byte(b), 0o640); err == nil {
		_ = os.Rename(tmp, filepath.Join(dir, "index.m3u8"))
	}
}

func (l *Library) startLive(x *Live, dir string) (err error) {
	if x.Record {
		if err := writeJSONFile(filepath.Join(dir, "live.json"), x); err != nil {
			return err
		}
		if x.file, err = os.OpenFile(filepath.Join(dir, "source"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640); err != nil {
			return err
		}
	}
	in, out, err := os.Pipe()
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(context.Background())
	said := &tail{max: 2000}
	args := liveArgs(x.Width, x.Height, dir)
	if x.plan != nil {
		args = x.plan.args(dir)
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	cmd.Stdin, cmd.Stderr = in, said
	err = cmd.Start()
	in.Close()
	if err != nil {
		stop()
		out.Close()
		return err
	}
	x.pipe, x.stop = out, stop
	go func() {
		err := cmd.Wait()
		stop()
		close(x.done)
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.lives[x.ID] == x { // it isn't ending: something's wrong with what comes in
			log.Printf("Live %s: %s", x.ID, lastLine(said.String(), err))
			x.Trouble = "The live picture stopped."
			l.tellLive(x)
		}
	}()
	return nil
}

// minding says when a stream can be watched, and ends it when nothing comes in any more or the drive fills up.
func (l *Library) minding(x *Live) {
	for tick := time.NewTicker(300 * time.Millisecond); ; <-tick.C {
		_, err := os.Stat(l.livePath(x.ID, "index.m3u8"))
		if err != nil && x.plan != nil && x.plan.both {
			x.plan.list(x, l.livePath(x.ID, ""))
		}
		l.mu.Lock()
		if l.lives[x.ID] != x {
			l.mu.Unlock()
			tick.Stop()
			return
		}
		if err == nil && !x.Ready {
			x.Ready = true
			l.tellLive(x)
			l.notify(x.as(), "live", x.Owner, x.Shown+" is live: “"+x.Title+"”", "#/live/"+x.ID, nil)
		}
		if n := x.watchers(); x.OBS && n != x.watching {
			x.watching = n
			l.tellLive(x)
		}
		quiet := time.Since(x.last) > liveQuiet || x.OBS && !x.on && time.Since(x.last) > liveQuiet/2 // OBS tries again within seconds
		l.mu.Unlock()
		if quiet || x.Record && freeSpace(l.dir) < l.minFree {
			l.endLive(x)
		}
	}
}

// ownLive finds a stream for who sends it.
func (l *Library) ownLive(id string, p Person) (*Live, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if x := l.lives[id]; x != nil && x.Owner == p.Name {
		return x, nil
	}
	return nil, errNoLive
}

func (s *Server) livePiece(w http.ResponseWriter, r *http.Request, p Person) error {
	l := s.lib
	x, err := l.ownLive(r.PathValue("id"), p)
	if err != nil {
		return err
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 0 {
		return errNotFound
	}
	// All of it first: a piece that broke off is sent again.
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPiece))
	if err != nil {
		return errors.New("that piece didn't come through")
	}
	x.feed.Lock()
	defer x.feed.Unlock()
	if x.closed {
		return errNoLive
	}
	if n > x.next {
		reply(w, http.StatusConflict, map[string]any{"error": "A piece is missing.", "next": x.next})
		return nil
	}
	if n == x.next { // else it's here already, and only the answer got lost
		if err := l.feedLive(x, b); err != nil {
			return err
		}
	}
	l.mu.Lock()
	x.last = time.Now()
	watching, trouble := x.watchers(), x.Trouble
	l.mu.Unlock()
	reply(w, http.StatusOK, map[string]any{"next": x.next, "watching": watching, "trouble": trouble})
	return nil
}

// watchers counts who asked for the list lately (called with the library's lock held).
func (x *Live) watchers() (n int) {
	for who, at := range x.viewers {
		if time.Since(at) > 15*time.Second {
			delete(x.viewers, who)
		} else {
			n++
		}
	}
	return n
}

// feedLive passes on what came in (called with feed held).
func (l *Library) feedLive(x *Live, b []byte) error {
	if x.closed {
		return errNoLive
	}
	if x.file != nil {
		if _, err := x.file.Write(b); err != nil {
			log.Printf("Live %s: recording: %v", x.ID, err)
			go l.endLive(x)
			return errors.New("the recording can't be written, so the stream ends")
		}
	}
	x.next++
	if x.pipe != nil {
		_ = x.pipe.SetWriteDeadline(time.Now().Add(20 * time.Second))
		if _, err := x.pipe.Write(b); err != nil { // ffmpeg is gone or stuck
			x.pipe.Close()
			x.pipe = nil
			x.stop()
		}
	}
	if x.pipe == nil && x.file == nil {
		go l.endLive(x)
		return errors.New("the live picture stopped")
	}
	l.mu.Lock()
	x.last = time.Now()
	l.mu.Unlock()
	return nil
}

func (s *Server) stopLive(w http.ResponseWriter, r *http.Request, p Person) error {
	l := s.lib
	l.mu.Lock()
	x := l.lives[r.PathValue("id")]
	may := x != nil && x.as().manages(p) && x.as().seenBy(p)
	l.mu.Unlock()
	if !may {
		return errNoLive
	}
	if x.OBS && x.Owner != p.Name { // OBS would call again at once
		l.mu.Lock()
		if m := l.people[x.Owner]; m != nil && m.OBS != nil {
			m.OBS.off = time.Now().Add(10 * time.Minute)
		}
		l.mu.Unlock()
	}
	l.endLive(x)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// endLive ends a stream. What was recorded becomes a video.
func (l *Library) endLive(x *Live) {
	x.feed.Lock()
	if x.closed {
		x.feed.Unlock()
		return
	}
	x.closed = true
	if x.from != nil {
		x.from.Close()
	}
	if x.pipe != nil {
		x.pipe.Close()
	}
	if x.file != nil {
		_ = x.file.Close()
	}
	some := x.next > 0
	x.feed.Unlock()

	l.mu.Lock()
	delete(l.lives, x.ID)
	l.ended[x.ID] = x
	l.events.Send("gone", map[string]string{"live": x.ID})
	l.mu.Unlock()
	go func() {
		select { // it finishes its list, so who's watching sees the end
		case <-x.done:
		case <-time.After(15 * time.Second):
			x.stop()
			<-x.done
		}
		if x.Record && some {
			l.keepLive(x)
		}
		time.Sleep(liveLinger)
		l.mu.Lock()
		delete(l.ended, x.ID)
		kept := !x.Record || !some || l.videos[x.ID] != nil
		l.mu.Unlock()
		if kept { // else it's tried again when the program starts
			_ = os.RemoveAll(l.livePath(x.ID, ""))
		}
	}()
}

// liveLinger is how long the last pieces stay for who's still watching them.
var liveLinger = 30 * time.Second

// keepLive makes a video of a recording. A browser writes no length in it and no places to skip to: that's put right by
// copying it into another file.
func (l *Library) keepLive(x *Live) {
	src, dir := l.livePath(x.ID, "source"), filepath.Join(l.dir, "videos", x.ID)
	if fi, err := os.Stat(src); err != nil || fi.Size() == 0 {
		return
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		log.Printf("Live %s: %v", x.ID, err)
		return
	}
	dst := filepath.Join(dir, "source")
	args := append([]string{"-hide_banner", "-nostdin", "-y", "-v", "error", "-fflags", "+genpts"}, inputArgs(src)...)
	if out, err := exec.Command("ffmpeg", append(args, "-map", "0:v:0", "-map", "0:a:0?", "-c", "copy", "-f", "matroska", "file:"+dst)...).CombinedOutput(); err != nil {
		log.Printf("Live %s: kept as the browser sent it: %s", x.ID, lastLine(string(out), err))
		if err := os.Rename(src, dst); err != nil {
			log.Printf("Live %s: %v", x.ID, err)
			return
		}
	}
	one := l.oneSize(nil)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.videos[x.ID] != nil {
		return
	}
	l.add(&Video{ID: x.ID, Print: fingerprint(dst), Title: x.Title, Owner: x.Owner, OwnerName: x.Shown, File: "live.mkv", Added: x.Began, Status: Checking, One: one,
		KeepOriginal: true, Private: x.Private, Only: x.Only, HasSource: true})
	// Kept until here: if the program stops meanwhile, it's done again.
	_ = os.Remove(l.livePath(x.ID, "live.json"))
}

// openLives keeps the recordings of streams that were on when the program stopped.
func (l *Library) openLives() {
	entries, _ := os.ReadDir(filepath.Join(l.dir, "live"))
	for _, e := range entries {
		if !idRe.MatchString(e.Name()) {
			continue
		}
		var x Live
		if b, err := os.ReadFile(l.livePath(e.Name(), "live.json")); err == nil && json.Unmarshal(b, &x) == nil && x.ID == e.Name() && x.Record {
			l.keepLive(&x)
			if l.videos[x.ID] == nil {
				if fi, err := os.Stat(l.livePath(x.ID, "source")); err == nil && fi.Size() > 0 {
					continue // it couldn't be kept now: left for the next time
				}
			}
		}
		_ = os.RemoveAll(l.livePath(e.Name(), ""))
	}
}

var liveFileRe = regexp.MustCompile(`^(?:(?:index|s[01])\.m3u8|init(?:_[01])?\.mp4|p(?:[01]_)?\d{5,9}\.m4s)$`)

func (s *Server) liveFile(w http.ResponseWriter, r *http.Request, p Person) error {
	l, id, name := s.lib, r.PathValue("id"), r.PathValue("file")
	if !liveFileRe.MatchString(name) {
		return errNotFound
	}
	l.mu.Lock()
	x := l.lives[id]
	if x == nil {
		x = l.ended[id]
	}
	ok := x != nil && x.as().seenBy(p)
	if ok && strings.HasSuffix(name, ".m3u8") && p.Name != x.Owner {
		who := p.Name
		if p.Guest {
			who = " " + r.Header.Get("X-Forwarded-For")
		}
		if len(x.viewers) < 1000 {
			x.viewers[who] = time.Now()
		}
	}
	l.mu.Unlock()
	if !ok {
		return errNotFound
	}
	f, err := os.Open(l.livePath(id, name))
	if err != nil {
		return errNotFound
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	kind := "video/mp4"
	w.Header().Set("Cache-Control", "private, max-age=60")
	if strings.HasSuffix(name, ".m3u8") {
		kind = "application/vnd.apple.mpegurl"
		w.Header().Set("Cache-Control", "no-store")
	}
	w.Header().Set("Content-Type", kind)
	http.ServeContent(w, r, "", fi.ModTime(), f)
	return nil
}
