package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What's made of a video when the server has nothing more urgent to do: small pictures of the whole of it, shown while
// moving along the timeline, and subtitles, written by a speech model (whisper.cpp) that runs here. The model's file is
// downloaded once; no sound or text ever leaves the server.

// Preview is preview.jpg: small pictures in rows of ten, one every so many seconds.
type Preview struct {
	Of     string  `json:"of"` // the Made of the video it shows
	Every  float64 `json:"every"`
	Count  int     `json:"count"` // 0 when it couldn't be made
	Width  int     `json:"width"` // of one
	Height int     `json:"height"`
}

// Subs is subtitles.vtt.
type Subs struct {
	Status  string  `json:"status"` // queued, making, ready, failed, or none (nobody speaks, or they were removed)
	Error   string  `json:"error,omitempty"`
	Lang    string  `json:"lang,omitempty"` // the language spoken, like "en"
	Want    string  `json:"want,omitempty"` // the language someone said it is
	Version string  `json:"version,omitempty"`
	Own     bool    `json:"own,omitempty"`     // someone's own file, which is never replaced by itself
	Percent float64 `json:"percent,omitempty"` // while they're made
	Others  []Other `json:"others,omitempty"`  // the same in other languages
}

type cue struct {
	From, To float64
	Text     string
}

type modelFile struct{ name, url, sum string }

// The models, checked against these sums. "small" knows about 100 languages.
var (
	speechModel = modelFile{"ggml-small-q5_1.bin", "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-small-q5_1.bin",
		"ae85e4a935d7a567bd102fe55afc16bb595bdb618e11b2fc7591bc08120411bb"}
	errModel = errors.New("the speech model couldn't be downloaded: it's tried again in an hour")
)

type extraJob struct {
	id   string
	stop context.CancelFunc
}

// nextExtra finds something to make, and what: "" for the timeline pictures (called with the lock held). Conversions and qualities go first.
func (l *Library) nextExtra() (*Video, string) {
	resting := l.resting() // then the others wait for the night, and only what's light or was asked for is done
	if !resting && (len(l.queue) > 0 || len(l.streamQueue) > 0) || len(l.stopping) > 0 || l.streaming != nil {
		return nil, ""
	}
	var list []*Video
	for _, v := range l.videos {
		if v.Status == Ready && v.Result != nil && v.Deleted == nil {
			list = append(list, v)
		}
	}
	slices.SortFunc(list, func(a, b *Video) int { return b.Added.Compare(a.Added) })
	for _, v := range list {
		if v.Preview == nil || v.Preview.Of != v.Made {
			return v, ""
		}
	}
	for _, v := range list {
		if !resting && l.needsSound(v) {
			return v, "intro"
		}
	}
	for _, v := range list {
		if v.waitingOther(Queued) != "" && !(v.waitingOther(Queued) == "en" && time.Now().Before(l.modelWait)) {
			return v, "other"
		}
	}
	if l.whisper == "" || time.Now().Before(l.modelWait) {
		return nil, ""
	}
	for _, asked := range []bool{true, false} { // the ones someone asked for first
		if !asked && resting {
			break
		}
		for _, v := range list {
			if v.Subs != nil && v.Subs.Status == Queued && (v.Subs.Want != "") == asked || !asked && v.Subs == nil && l.autoSubs {
				return v, "subs"
			}
		}
	}
	return nil, ""
}

// RunExtras makes them, one at a time.
func (l *Library) RunExtras(ctx context.Context) {
	old, _ := filepath.Glob(filepath.Join(l.dir, "videos", "*", "speech.*")) // from when the program was cut off
	for _, f := range old {
		_ = os.Remove(f)
	}
	l.mu.Lock()
	for _, v := range l.videos {
		if v.Subs != nil && v.Subs.Status == Making {
			v.Subs = &Subs{Status: Queued, Want: v.Subs.Want}
		}
		if lang := v.waitingOther(Making); lang != "" {
			v.setOther(lang, &Other{Lang: lang, Status: Queued})
		}
	}
	l.mu.Unlock()
	for ctx.Err() == nil {
		l.mu.Lock()
		v, what := l.nextExtra()
		if v == nil {
			l.mu.Unlock()
			select {
			case <-ctx.Done():
			case <-l.extraWake:
			case <-time.After(5 * time.Minute): // the model's download is due again, perhaps
			}
			continue
		}
		job, stop := context.WithCancel(ctx)
		x := &extraJob{id: v.ID, stop: stop}
		l.extra = x
		c := *v
		lang := ""
		if what == "other" {
			lang = v.waitingOther(Queued)
			v.setOther(lang, &Other{Lang: lang, Status: Making})
			c = *v
			l.changed(v)
		}
		if what == "subs" {
			want := ""
			if v.Subs != nil {
				want = v.Subs.Want
			}
			v.Subs = &Subs{Status: Making, Want: want}
			c = *v
			l.changed(v)
		}
		l.mu.Unlock()
		switch what {
		case "subs":
			l.makeSubs(job, x, c)
		case "intro":
			l.findIntro(job, x, c)
		case "other":
			l.makeOther(job, x, c, lang)
		default:
			l.makePreview(job, x, c)
		}
		stop()
	}
}

func (l *Library) wakeExtras() {
	select {
	case l.extraWake <- struct{}{}:
	default:
	}
}

// finishExtra lets f keep what was made, unless the video changed or went away meanwhile.
func (l *Library) finishExtra(x *extraJob, made string, f func(v *Video)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.extra != x {
		return
	}
	l.extra = nil
	if v := l.videos[x.id]; v != nil && v.Made == made {
		f(v)
		l.changed(v)
	}
}

// stopExtra ends what is being made of a video, as it's about to change (called with the lock held).
func (l *Library) stopExtra(id string) {
	if l.extra != nil && l.extra.id == id {
		l.extra.stop()
		l.extra = nil
		if v := l.videos[id]; v != nil && v.Subs != nil && v.Subs.Status == Making {
			v.Subs = &Subs{Status: Queued, Want: v.Subs.Want}
		}
		if v := l.videos[id]; v != nil {
			if lang := v.waitingOther(Making); lang != "" {
				v.setOther(lang, &Other{Lang: lang, Status: Queued})
			}
		}
	}
}

func (l *Library) makePreview(ctx context.Context, x *extraJob, v Video) {
	in := v.Result
	p := &Preview{Of: v.Made, Every: max(1, in.Duration/100), Height: 90}
	p.Width = max(2, int(math.Round(float64(in.Width)*90/float64(max(1, in.Height))/2))*2)
	p.Count = min(100, max(1, int(math.Ceil(in.Duration/p.Every))))
	part := l.path(v.ID, "preview.new.jpg")
	// Only the key frames are decoded: that's quick, and near enough. The last one stays until the rows are full.
	args := append([]string{"-hide_banner", "-nostdin", "-y", "-v", "error", "-skip_frame", "nokey"}, inputArgs(l.path(v.ID, "video.mp4"))...)
	args = append(args, "-an", "-vf", fmt.Sprintf("tpad=stop=-1:stop_mode=clone,fps=1/%.4f,scale=%d:%d,setsar=1,tile=10x%d", p.Every, p.Width, p.Height, (p.Count+9)/10), "-frames:v", "1", "-q:v", "5",
		"-threads", strconv.Itoa(l.threads), "-f", "image2", "-update", "1", "file:"+part)
	out, err := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput()
	if err == nil {
		if fi, serr := os.Stat(part); serr != nil || fi.Size() == 0 {
			err = errors.New("no picture came out")
		}
	}
	if err != nil && ctx.Err() == nil {
		log.Printf("%s (%s): no timeline pictures: %s", v.name(), v.ID, lastLine(string(out), err))
		p.Count = 0
	}
	if ctx.Err() == nil {
		l.finishExtra(x, v.Made, func(v *Video) {
			if p.Count > 0 && os.Rename(part, l.path(v.ID, "preview.jpg")) != nil {
				p.Count = 0
			}
			v.Preview = p
		})
	}
	_ = os.Remove(part)
}

var percentRe = regexp.MustCompile(`progress = +(\d+)%`)

func (l *Library) makeSubs(ctx context.Context, x *extraJob, v Video) {
	s := &Subs{Status: Ready, Version: newID(), Want: v.Subs.Want}
	var cues []cue
	var err error
	if v.Result.Audio != "" {
		s.Lang, cues, err = l.listen(ctx, v, s.Want, false, func(percent float64) {
			l.mu.Lock()
			defer l.mu.Unlock()
			if v := l.videos[x.id]; l.extra == x && v != nil && v.Subs != nil {
				c := *v.Subs
				c.Percent = percent
				v.Subs = &c
				l.tell(v)
			}
		})
	}
	if ctx.Err() != nil {
		return // stopped, or the program is ending: it's queued again
	}
	if errors.Is(err, errModel) {
		l.mu.Lock()
		l.modelWait = time.Now().Add(time.Hour)
		l.mu.Unlock()
	}
	l.finishExtra(x, v.Made, func(v *Video) {
		switch {
		case errors.Is(err, errModel):
			s = &Subs{Status: Queued, Want: s.Want, Error: sentence(err)}
		case err != nil:
			log.Printf("%s (%s): no subtitles: %v", v.name(), v.ID, err)
			s = &Subs{Status: Failed, Error: sentence(err)}
		case len(cues) == 0:
			s = &Subs{Status: None, Lang: s.Lang}
		default:
			if err := l.writeCues(v.ID, cues); err != nil {
				s = &Subs{Status: Failed, Error: sentence(err)}
			}
		}
		v.Subs = s
	})
}

// listen writes down what's said in a video, or with english its translation. lang is what's spoken, if that's known.
func (l *Library) listen(ctx context.Context, v Video, lang string, english bool, tell func(percent float64)) (string, []cue, error) {
	wav, base := l.path(v.ID, "speech.wav"), l.path(v.ID, "speech")
	defer func() { _ = os.Remove(wav); _ = os.Remove(base + ".json") }()
	model, err := l.model(ctx, speechModel)
	if err != nil {
		return "", nil, err
	}
	if free := freeSpace(l.dir); free < l.minFree+int64(v.Result.Duration*32000) {
		return "", nil, errors.New("there isn't enough room on the drive to make subtitles")
	}
	args := append([]string{"-hide_banner", "-nostdin", "-y", "-v", "error"}, inputArgs(l.path(v.ID, "video.mp4"))...)
	if out, err := exec.CommandContext(ctx, "ffmpeg", append(args, "-map", "0:a:0", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", "-f", "wav", "file:"+wav)...).CombinedOutput(); err != nil {
		return "", nil, fmt.Errorf("the sound can't be read: %s", lastLine(string(out), err))
	}
	args = []string{"-m", model, "-f", wav, "-l", cmp.Or(lang, "auto"), "-t", strconv.Itoa(l.threads), "-oj", "-of", base, "-pp", "-sns"}
	if english {
		args = append(args, "-tr")
	}
	cmd := exec.CommandContext(ctx, l.whisper, args...)
	cmd.Stdout = io.Discard
	pipe, err := cmd.StderrPipe()
	if err != nil {
		return "", nil, err
	}
	if err := cmd.Start(); err != nil {
		return "", nil, err
	}
	said := &tail{max: 2000}
	sc := bufio.NewScanner(io.TeeReader(pipe, said))
	for sc.Scan() {
		if m := percentRe.FindStringSubmatch(sc.Text()); m != nil {
			tell(number(m[1]))
		}
	}
	_, _ = io.Copy(io.Discard, pipe)
	if err := cmd.Wait(); err != nil {
		return "", nil, fmt.Errorf("the speech model stopped: %s", lastLine(said.String(), err))
	}
	b, err := os.ReadFile(base + ".json")
	if err != nil {
		return "", nil, err
	}
	return readSpeech(b)
}

// readSpeech reads what the speech model heard. It makes things up in silence and music: the same line over and over, or
// a note between brackets. Those are left out.
func readSpeech(b []byte) (string, []cue, error) {
	var in struct {
		Result struct {
			Language string `json:"language"`
		} `json:"result"`
		Transcription []struct {
			Offsets struct{ From, To float64 } `json:"offsets"`
			Text    string                     `json:"text"`
		} `json:"transcription"`
	}
	if err := json.Unmarshal(bytes.ToValidUTF8(b, nil), &in); err != nil {
		return "", nil, errors.New("what the speech model wrote can't be read")
	}
	var out []cue
	for _, t := range in.Transcription {
		text := strings.Join(strings.Fields(t.Text), " ")
		if text == "" || strings.Trim(text, ".…-– ♪*") == "" || strings.HasPrefix(text, "[") && strings.HasSuffix(text, "]") || strings.HasPrefix(text, "(") && strings.HasSuffix(text, ")") {
			continue
		}
		c := cue{t.Offsets.From / 1000, t.Offsets.To / 1000, text}
		if n := len(out); n > 0 && out[n-1].Text == text {
			out[n-1].To = min(c.To, out[n-1].From+8)
			continue
		}
		if c.To > c.From {
			out = append(out, c)
		}
	}
	return in.Result.Language, out, nil
}

// model gives the path of a model's file, downloaded the first time.
func (l *Library) model(ctx context.Context, m modelFile) (string, error) {
	path := filepath.Join(l.dir, "models", m.name)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	err := func() error {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			return err
		}
		log.Printf("Downloading the speech model for subtitles: %s", m.url)
		ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, "GET", m.url, nil)
		if err != nil {
			return err
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return fmt.Errorf("the site answered %d", res.StatusCode)
		}
		f, err := os.Create(path + ".new")
		if err != nil {
			return err
		}
		defer os.Remove(path + ".new")
		sum := sha256.New()
		_, err = io.Copy(io.MultiWriter(f, sum), io.LimitReader(res.Body, 4<<30))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		if got := hex.EncodeToString(sum.Sum(nil)); got != m.sum {
			return errors.New("the file isn't the one expected")
		}
		return os.Rename(path+".new", path)
	}()
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("The speech model couldn't be downloaded: %v", err)
		}
		return "", errModel
	}
	return path, nil
}

// ---- subtitle files

var cueRe = regexp.MustCompile(`^\s*(?:(\d+):)?(\d{1,2}):(\d{2})[.,](\d{1,3})\s*-->\s*(?:(\d+):)?(\d{1,2}):(\d{2})[.,](\d{1,3})`)
var tagRe = regexp.MustCompile(`<[^>]*>|\{\\[^}]*\}`)

// readCues reads WebVTT or SubRip.
func readCues(text string) []cue {
	var out []cue
	at := func(m []string) float64 {
		ms := number((m[3] + "00")[:3])
		return number(m[0])*3600 + number(m[1])*60 + number(m[2]) + ms/1000
	}
	open := false
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		if m := cueRe.FindStringSubmatch(line); m != nil {
			c := cue{From: at(m[1:5]), To: at(m[5:9])}
			if open = c.To > c.From; open {
				out = append(out, c)
			}
			continue
		}
		if strings.TrimSpace(line) == "" {
			open = false
			continue
		}
		if open {
			c := &out[len(out)-1]
			if c.Text != "" {
				c.Text += "\n"
			}
			c.Text += strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(line, "")))
		}
	}
	return slices.DeleteFunc(out, func(c cue) bool { return c.Text == "" })
}

func cueTime(s float64) string {
	ms := int(math.Round(max(0, s) * 1000))
	return fmt.Sprintf("%02d:%02d:%02d.%03d", ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
}

func (l *Library) writeCues(id string, cues []cue) error {
	return l.writeCuesTo(l.path(id, "subtitles.vtt"), cues)
}

func (l *Library) writeCuesTo(path string, cues []cue) error {
	var b strings.Builder
	b.WriteString("WEBVTT\n")
	safe := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	for _, c := range cues {
		fmt.Fprintf(&b, "\n%s --> %s\n%s\n", cueTime(c.From), cueTime(c.To), safe.Replace(c.Text))
	}
	part := path + ".new"
	if err := os.WriteFile(part, []byte(b.String()), 0o640); err != nil {
		return err
	}
	return os.Rename(part, path)
}

// moveCues fits someone's own subtitles to a video whose start was moved.
func moveCues(cues []cue, by, length float64) []cue {
	var out []cue
	for _, c := range cues {
		c.From, c.To = max(0, c.From+by), min(length, c.To+by)
		if c.To-c.From > 0.1 {
			out = append(out, c)
		}
	}
	return out
}

var langRe = regexp.MustCompile(`^[a-z]{2,3}$`)

func (s *Server) makeSubtitles(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.mine(r, p)
	if err != nil {
		return err
	}
	in := struct{ Lang string }{"auto"}
	if r.ContentLength != 0 {
		if err := read(w, r, &in); err != nil {
			return err
		}
	}
	if in.Lang != "auto" && !langRe.MatchString(in.Lang) {
		return errors.New("choose one of the listed languages")
	}
	if s.lib.whisper == "" {
		return errors.New("this server can't make subtitles: it has no speech model program")
	}
	return s.change(w, p, v.ID, func(v *Video) error {
		if v.Status != Ready || v.Deleted != nil {
			return errors.New("the video has to be ready first")
		}
		s.lib.stopExtra(v.ID)
		v.Subs = &Subs{Status: Queued, Want: in.Lang}
		s.lib.modelWait = time.Time{}
		return nil
	})
}

func (s *Server) ownSubtitles(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.mine(r, p)
	if err != nil {
		return err
	}
	var in struct{ Text string }
	if err := readBig(w, r, &in); err != nil {
		return err
	}
	cues := readCues(in.Text)
	if len(cues) == 0 {
		return errors.New("that isn't a subtitle file: choose an .srt or .vtt file")
	}
	return s.change(w, p, v.ID, func(v *Video) error {
		s.lib.stopExtra(v.ID)
		if err := s.lib.writeCues(v.ID, cues); err != nil {
			return err
		}
		v.Subs = &Subs{Status: Ready, Version: newID(), Own: true}
		return nil
	})
}

func (s *Server) removeSubtitles(id string) (Video, error) {
	return s.lib.Change(id, func(v *Video) error {
		s.lib.stopExtra(id)
		_ = os.Remove(s.lib.path(id, "subtitles.vtt"))
		v.Subs = &Subs{Status: None}
		return nil
	})
}

// ---- searching for what was said

type spoken struct {
	version string
	cues    []cue
}

type said struct {
	At   float64 `json:"at"`
	Text string  `json:"text"`
}

func (l *Library) cuesOf(v *Video) []cue {
	if v.Subs == nil || v.Subs.Status != Ready {
		return nil
	}
	l.spokenMu.Lock()
	defer l.spokenMu.Unlock()
	if x, ok := l.spoken[v.ID]; ok && x.version == v.Subs.Version {
		return x.cues
	}
	b, err := os.ReadFile(l.path(v.ID, "subtitles.vtt"))
	if err != nil {
		return nil
	}
	x := spoken{v.Subs.Version, readCues(string(b))}
	l.spoken[v.ID] = x
	return x.cues
}

// search finds the moments where all the words are said, close together.
func (s *Server) search(w http.ResponseWriter, r *http.Request, p Person) error {
	words := strings.Fields(strings.ToLower(clip(r.URL.Query().Get("q"), 200)))
	type found struct {
		ID   string `json:"id"`
		Said []said `json:"said"`
	}
	out := []found{}
	if len(words) > 0 && len(strings.Join(words, "")) >= 2 {
		for _, v := range s.lib.List() {
			if v.Deleted != nil || !v.seenBy(p) || len(out) >= 50 {
				continue
			}
			f := found{ID: v.ID}
			cues := s.lib.cuesOf(&v)
			for i := 0; i < len(cues) && len(f.Said) < 3; i++ {
				text := cues[i].Text
				all := func(t string) bool {
					t = strings.ToLower(t)
					return !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(t, w) })
				}
				if !all(text) { // a sentence often goes on in the next line
					if i+1 >= len(cues) || all(cues[i+1].Text) || !all(text+" "+cues[i+1].Text) {
						continue
					}
					text += " " + cues[i+1].Text
				}
				f.Said = append(f.Said, said{cues[i].From, clip(strings.ReplaceAll(text, "\n", " "), 200)})
			}
			if len(f.Said) > 0 {
				out = append(out, f)
			}
		}
	}
	reply(w, http.StatusOK, out)
	return nil
}
