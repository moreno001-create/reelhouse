package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A container on a Mac can't use its video chip. Homeport can: when REELHOUSE_HELPER_URL and _KEY are set, conversions are
// done there, on the same files. If that doesn't work, the processor does it here, as always.

type helper struct {
	url, key string
	readsNo  sync.Map // codecs this computer's chip can't read, only write
}

func newHelper(url, key string) *helper {
	if url == "" || key == "" {
		return nil
	}
	return &helper{url: strings.TrimSuffix(url, "/"), key: key}
}

// helperJob says what to make. The files are in the data folder; it's never a command.
type helperJob struct {
	Src    string  `json:"src"`
	Video  int     `json:"video"`
	Audio  int     `json:"audio"` // -1 without sound
	From   float64 `json:"from,omitempty"`
	Length float64 `json:"length,omitempty"`
	Max60  bool    `json:"max60,omitempty"`
	// Software: the processor reads it, the chip writes. A Homeport that doesn't know this tries the chip for both.
	Software bool        `json:"software,omitempty"`
	Outputs  []helperOut `json:"outputs"`
}

type helperOut struct {
	Dst      string `json:"dst"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	MaxRate  int64  `json:"maxRate,omitempty"`
	Keys     string `json:"keys"` // where key frames go: every2s, or source for where src has them
	Sound    string `json:"sound,omitempty"`
	Channels int    `json:"channels,omitempty"`
}

var errHelper = errors.New("the video chip couldn't do it")

// can says whether it's a job for the chip: HDR and interlaced pictures need more work than it does.
func (x *helper) can(in *Info, p *Plan) bool {
	return x != nil && p.Mode == "full" && in.HDR == "" && !in.interlaced
}

func (x *helper) do(ctx context.Context, job helperJob, duration float64, tell func(Progress)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	b, _ := json.Marshal(job)
	req, err := http.NewRequestWithContext(ctx, "POST", x.url+"/convert", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+x.key)
	req.Header.Set("Content-Type", "application/json")
	res, err := (&http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 30 * time.Second}}).Do(req)
	if err != nil {
		return errHelper
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return fmt.Errorf("%w: %s", errHelper, strings.TrimSpace(string(text)))
	}
	// It answers with ffmpeg's progress, and a last line with how it went.
	last := &tail{max: 1000}
	readProgress(io.TeeReader(res.Body, last), duration, func(p Progress) { p.Chip = true; tell(p) })
	if ctx.Err() != nil {
		return ctx.Err()
	}
	lines := strings.Split(strings.TrimSpace(last.String()), "\n")
	how, ok := strings.CutPrefix(lines[len(lines)-1], "result=")
	if !ok || how != "ok" {
		return fmt.Errorf("%w: %s", errHelper, how)
	}
	return nil
}

// convertBest uses the video chip when there is one, else the processor.
func (l *Library) convertBest(ctx context.Context, in *Info, p *Plan, trim *Trim, id string, tell func(Progress)) error {
	src, dst := l.path(id, "source"), l.path(id, "converting.mp4")
	if l.helper.can(in, p) {
		err := l.onChip(ctx, in, p, trim, id, dst, tell)
		if err == nil || ctx.Err() != nil {
			return err
		}
		log.Printf("%s: converting on the processor instead: %v", id, err)
	}
	return convert(ctx, in, p, trim, src, dst, l.threads, tell)
}

func (l *Library) onChip(ctx context.Context, in *Info, p *Plan, trim *Trim, id, dst string, tell func(Progress)) error {
	chip, length := l.path(id, "chip.mp4"), trim.length(in.Duration)
	defer func() { _ = os.Remove(chip) }()
	job := helperJob{Src: path.Join("videos", id, "source"), Video: in.videoIndex, Audio: in.audioIndex, Max60: in.FPS > 61,
		Outputs: []helperOut{{Dst: path.Join("videos", id, "chip.mp4"), Width: p.Width, Height: p.Height, Keys: "every2s"}}}
	if trim != nil {
		job.From, job.Length = trim.From, length
	}
	if in.audioIndex >= 0 {
		job.Outputs[0].Sound = "copy"
		if p.Audio == "AAC" && in.audioCodec != "aac" || trim != nil {
			job.Outputs[0].Sound, job.Outputs[0].Channels = "aac", min(2, in.Channels)
		}
	}
	_, job.Software = l.helper.readsNo.Load(in.videoCodec)
	err := l.helper.do(ctx, job, length, tell)
	if err != nil && ctx.Err() == nil && in.videoCodec == "av1" && !job.Software { // chips before the M3 can't read it
		job.Software = true
		if err = l.helper.do(ctx, job, length, tell); err == nil {
			l.helper.readsNo.Store(in.videoCodec, true)
		}
	}
	if err != nil {
		return err
	}
	out, err := probe(ctx, chip, "video.mp4")
	if err != nil || out.videoCodec != "h264" || out.Duration < length*0.9 || out.Width != p.Width || (out.audioIndex >= 0) != (in.audioIndex >= 0) {
		return fmt.Errorf("%w: what it made isn't right", errHelper)
	}
	// What the player needs first goes to the front of the file; that's copying.
	args := append([]string{"-hide_banner", "-nostdin", "-y", "-v", "error", "-progress", "pipe:1", "-nostats"}, inputArgs(chip)...)
	return run(ctx, append(args, "-map", "0", "-c", "copy", "-map_metadata", "-1", "-movflags", "+faststart", "-f", "mp4", "file:"+dst), length, func(Progress) {})
}

// makeQualities makes the other qualities of a video, on the video chip when there is one.
func (l *Library) makeQualities(ctx context.Context, in *Info, qs []Quality, id, dir string, tell func(Progress)) error {
	src := l.path(id, "video.mp4")
	if l.helper != nil && in.HDR == "" {
		var files []string
		job := helperJob{Src: path.Join("videos", id, "video.mp4"), Video: in.videoIndex, Audio: -1}
		for i, q := range qs[1:] {
			name := fmt.Sprintf("chip-%d.mp4", i+1)
			files = append(files, l.path(id, name))
			job.Outputs = append(job.Outputs, helperOut{Dst: path.Join("videos", id, name), Width: q.Width, Height: q.Height, MaxRate: q.max, Keys: "source"})
		}
		err := l.helper.do(ctx, job, in.Duration, tell)
		if err == nil {
			err = run(ctx, packArgs(in, qs, src, files, dir), in.Duration, func(Progress) {})
		}
		if err == nil {
			err = sameCuts(dir, len(qs))
		}
		for _, f := range files {
			_ = os.Remove(f)
		}
		if err == nil || ctx.Err() != nil {
			return err
		}
		log.Printf("%s: making its qualities on the processor instead: %v", id, err)
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		if err := os.Mkdir(dir, 0o750); err != nil {
			return err
		}
	}
	return run(ctx, streamArgs(in, qs, src, dir, max(1, l.threads/2)), in.Duration, tell)
}

// packArgs cuts qualities that are made already into pieces.
func packArgs(in *Info, qs []Quality, src string, files []string, dir string) []string {
	args := append([]string{"-hide_banner", "-nostdin", "-y", "-v", "error", "-progress", "pipe:1", "-nostats"}, inputArgs(src)...)
	for _, f := range files {
		args = append(args, inputArgs(f)...)
	}
	streams := make([]string, len(qs))
	for i := range qs {
		v := "0:" + strconv.Itoa(in.videoIndex)
		if i > 0 {
			v = strconv.Itoa(i) + ":v:0"
		}
		args = append(args, "-map", v)
		streams[i] = fmt.Sprintf("v:%d", i)
		if in.audioIndex >= 0 {
			args = append(args, "-map", "0:"+strconv.Itoa(in.audioIndex))
			streams[i] += fmt.Sprintf(",a:%d", i)
		}
	}
	args = append(args, "-map_metadata", "-1", "-map_chapters", "-1", "-c:v", "copy")
	return append(args, hlsArgs(in, streams, dir)...)
}

// sameCuts checks that the pieces of every quality begin at the same moments, so a player can change at any of them.
func sameCuts(dir string, n int) error {
	var first []float64
	for i := range n {
		b, err := os.ReadFile(filepath.Join(dir, strconv.Itoa(i)+".m3u8"))
		if err != nil {
			return err
		}
		var cuts []float64
		at := 0.0
		for _, m := range pieceRe.FindAllStringSubmatch(string(b), -1) {
			at += number(m[1])
			cuts = append(cuts, at)
		}
		if i == 0 {
			first = cuts
			continue
		}
		if len(cuts) != len(first) {
			return fmt.Errorf("%w: the pieces don't match", errHelper)
		}
		for k := range cuts {
			if d := cuts[k] - first[k]; d > 0.15 || d < -0.15 {
				return fmt.Errorf("%w: the pieces don't match", errHelper)
			}
		}
	}
	return nil
}
