package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Info is what a video file is made of.
type Info struct {
	Container  string  `json:"container"`
	Size       int64   `json:"size"`
	Duration   float64 `json:"duration"` // seconds
	Bitrate    int64   `json:"bitrate"`  // of the whole file, bits a second
	Video      string  `json:"video"`    // H.264, HEVC…
	Profile    string  `json:"profile,omitempty"`
	Width      int     `json:"width"` // as it's shown (turned upright, square pixels)
	Height     int     `json:"height"`
	FPS        float64 `json:"fps"`
	Bits       int     `json:"bits,omitempty"`
	HDR        string  `json:"hdr,omitempty"` // HDR10, HLG or ""
	Audio      string  `json:"audio,omitempty"`
	Channels   int     `json:"channels,omitempty"`
	SampleRate int     `json:"sampleRate,omitempty"`

	videoCodec, audioCodec, pixFmt string
	videoIndex, audioIndex         int
	interlaced                     bool
	recorded                       time.Time
}

// Plan is what is done to a video so that it plays in every browser.
type Plan struct {
	Mode   string `json:"mode"` // copy (nothing is converted), audio (only the sound is) or full
	Video  string `json:"video"`
	Audio  string `json:"audio,omitempty"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Why    string `json:"why"`
}

// Progress is how far a conversion is.
type Progress struct {
	Chip    bool    `json:"chip,omitempty"` // the computer's video chip does it
	Percent float64 `json:"percent"`
	FPS     float64 `json:"fps"`
	Speed   float64 `json:"speed"` // times real time
	Left    float64 `json:"left"`  // seconds, 0 when it isn't known
	Size    int64   `json:"size"`  // written so far
}

// Only files that hold their video themselves: playlist formats could make ffmpeg open other files or addresses.
const formats = "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi,mpegts,mpeg,mpegvideo,flv,asf,ogg,mxf,dv,h264,hevc"

func inputArgs(path string) []string {
	return []string{"-protocol_whitelist", "file,pipe", "-format_whitelist", formats, "-i", "file:" + path}
}

var codecNames = map[string]string{"h264": "H.264", "hevc": "HEVC (H.265)", "av1": "AV1", "vp9": "VP9", "vp8": "VP8", "mpeg4": "MPEG-4",
	"mpeg2video": "MPEG-2", "mpeg1video": "MPEG-1", "prores": "ProRes", "mjpeg": "Motion JPEG", "wmv3": "WMV 9", "vc1": "VC-1", "dvvideo": "DV",
	"theora": "Theora", "h263": "H.263", "flv1": "Sorenson H.263", "msmpeg4v3": "DivX 3", "aac": "AAC", "mp3": "MP3", "opus": "Opus", "vorbis": "Vorbis",
	"ac3": "Dolby Digital", "eac3": "Dolby Digital Plus", "dts": "DTS", "truehd": "Dolby TrueHD", "flac": "FLAC", "alac": "Apple Lossless",
	"wmav2": "WMA", "mp2": "MP2", "amr_nb": "AMR"}

func codecName(c string) string {
	if n := codecNames[c]; n != "" {
		return n
	}
	if strings.HasPrefix(c, "pcm_") {
		return "PCM"
	}
	return strings.ToUpper(c)
}

func containerName(format, name string) string {
	switch first, _, _ := strings.Cut(format, ","); first {
	case "mov":
		if strings.HasSuffix(strings.ToLower(name), ".mov") {
			return "QuickTime"
		}
		return "MP4"
	case "matroska":
		if strings.HasSuffix(strings.ToLower(name), ".webm") {
			return "WebM"
		}
		return "Matroska"
	case "mpegts":
		return "MPEG-TS"
	case "asf":
		return "Windows Media"
	default:
		return strings.ToUpper(first)
	}
}

var errNoVideo = errors.New("there's no video in this file")

// probe reads what a file is made of. name is what it was called when it was uploaded.
func probe(ctx context.Context, path, name string) (*Info, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffprobe", append([]string{"-v", "error", "-print_format", "json", "-show_format", "-show_streams"}, inputArgs(path)...)...)
	var errText bytes.Buffer
	cmd.Stderr = &errText
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("this file can't be read as a video (it may be damaged, or not a video)")
	}
	var p struct {
		Format struct {
			Name     string            `json:"format_name"`
			Duration string            `json:"duration"`
			Size     string            `json:"size"`
			Bitrate  string            `json:"bit_rate"`
			Tags     map[string]string `json:"tags"`
		} `json:"format"`
		Streams []struct {
			Index       int            `json:"index"`
			Type        string         `json:"codec_type"`
			Codec       string         `json:"codec_name"`
			Profile     string         `json:"profile"`
			Width       int            `json:"width"`
			Height      int            `json:"height"`
			PixFmt      string         `json:"pix_fmt"`
			SAR         string         `json:"sample_aspect_ratio"`
			FPS         string         `json:"avg_frame_rate"`
			RFPS        string         `json:"r_frame_rate"`
			Duration    string         `json:"duration"`
			Transfer    string         `json:"color_transfer"`
			FieldOrder  string         `json:"field_order"`
			Channels    int            `json:"channels"`
			SampleRate  string         `json:"sample_rate"`
			Disposition map[string]int `json:"disposition"`
			SideData    []struct {
				Rotation float64 `json:"rotation"`
			} `json:"side_data_list"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &p); err != nil {
		return nil, err
	}
	in := &Info{Container: containerName(p.Format.Name, name), Duration: number(p.Format.Duration), Size: int64(number(p.Format.Size)),
		Bitrate: int64(number(p.Format.Bitrate)), videoIndex: -1, audioIndex: -1}
	in.recorded, _ = time.Parse(time.RFC3339, p.Format.Tags["creation_time"])
	for _, s := range p.Streams {
		switch {
		case s.Type == "video" && in.videoIndex < 0 && s.Disposition["attached_pic"] == 0 && s.Width > 0: // not a cover picture
			in.videoIndex, in.videoCodec, in.Video, in.Profile, in.pixFmt = s.Index, s.Codec, codecName(s.Codec), s.Profile, s.PixFmt
			in.Width, in.Height = s.Width, s.Height
			if a, b, ok := ratio(s.SAR); ok && a != b {
				in.Width = int(math.Round(float64(in.Width) * a / b))
			}
			for _, d := range s.SideData {
				if r := int(math.Abs(d.Rotation)); r == 90 || r == 270 {
					in.Width, in.Height = in.Height, in.Width
				}
			}
			for _, f := range []string{s.FPS, s.RFPS} {
				if a, b, ok := ratio(f); ok && in.FPS == 0 {
					in.FPS = math.Round(a/b*100) / 100
				}
			}
			in.Bits = 8
			for _, b := range []int{10, 12, 16} {
				if strings.Contains(s.PixFmt, "p"+strconv.Itoa(b)) || strings.Contains(s.PixFmt, "p0"+strconv.Itoa(b)) {
					in.Bits = b
				}
			}
			switch s.Transfer {
			case "smpte2084":
				in.HDR = "HDR10"
			case "arib-std-b67":
				in.HDR = "HLG"
			}
			in.interlaced = s.FieldOrder != "" && s.FieldOrder != "progressive" && s.FieldOrder != "unknown"
			if in.Duration == 0 {
				in.Duration = number(s.Duration)
			}
		case s.Type == "audio" && in.audioIndex < 0 && s.Codec != "" && s.Channels > 0:
			in.audioIndex, in.audioCodec, in.Audio, in.Channels, in.SampleRate = s.Index, s.Codec, codecName(s.Codec), s.Channels, int(number(s.SampleRate))
		}
	}
	if in.videoIndex < 0 {
		return nil, errNoVideo
	}
	return in, nil
}

func number(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}

// ratio reads "30000/1001" or "4:3".
func ratio(s string) (a, b float64, ok bool) {
	x, y, found := strings.Cut(strings.Replace(s, ":", "/", 1), "/")
	a, b = number(x), number(y)
	return a, b, found && a > 0 && b > 0
}

// planFor decides what to do with a video. maxShort is the most its shorter side may be (1080 for "1080p"), 0 to keep
// its size.
func planFor(in *Info, maxShort int, trim *Trim) *Plan {
	p := &Plan{Mode: "full", Video: "H.264", Width: in.Width, Height: in.Height}
	if short := min(in.Width, in.Height); maxShort > 0 && short > maxShort {
		p.Width = in.Width * maxShort / short
		p.Height = in.Height * maxShort / short
	}
	smaller := p.Width != in.Width
	var why []string
	if in.videoCodec != "h264" {
		why = append(why, in.Video+" doesn't play in every browser")
	} else {
		if in.pixFmt != "yuv420p" && in.pixFmt != "yuvj420p" {
			why = append(why, "this kind of H.264 (10-bit, or fuller color) doesn't play in browsers")
		}
		if in.interlaced {
			why = append(why, "it's interlaced")
		}
	}
	if smaller {
		why = append(why, fmt.Sprintf("it's made smaller, to %dp", maxShort))
	}
	if trim != nil {
		why = append(why, "it's trimmed")
	}
	audioOK := in.audioIndex < 0 || in.audioCodec == "aac" || in.audioCodec == "mp3"
	if in.audioIndex >= 0 {
		p.Audio = "AAC"
		if audioOK && trim == nil {
			p.Audio = in.Audio
		}
	}
	switch {
	case len(why) > 0:
		p.Width, p.Height = max(2, p.Width/2*2), max(2, p.Height/2*2) // H.264 needs even sizes
	case !audioOK:
		p.Mode, why = "audio", []string{in.Audio + " sound doesn't play in every browser; the picture is kept as it is"}
	default:
		p.Mode, why = "copy", []string{"It already plays everywhere, so it's kept as it is, with no loss of quality"}
	}
	p.Why = strings.Join(why, ", and ")
	p.Why = strings.ToUpper(p.Why[:1]) + p.Why[1:] + "."
	return p
}

// toSDR turns HDR colors into ones every screen shows (without it they look gray).
var toSDR = "zscale=t=linear:npl=203,format=gbrpf32le,zscale=p=bt709,tonemap=mobius:desat=0,zscale=t=bt709:m=bt709:r=tv,format=yuv420p"

// findFilters leaves the HDR conversion out where ffmpeg was built without zscale (HDR videos then look paler).
func findFilters() bool {
	out, _ := exec.Command("ffmpeg", "-hide_banner", "-filters").Output()
	if !bytes.Contains(out, []byte(" zscale ")) {
		toSDR = "format=yuv420p"
		return false
	}
	return true
}

func convertArgs(in *Info, p *Plan, trim *Trim, src, dst string, threads int) []string {
	args := []string{"-hide_banner", "-nostdin", "-y", "-v", "error", "-progress", "pipe:1", "-nostats"}
	if trim != nil {
		args = append(args, "-ss", strconv.FormatFloat(trim.From, 'f', 3, 64), "-t", strconv.FormatFloat(trim.length(in.Duration), 'f', 3, 64))
	}
	args = append(args, inputArgs(src)...)
	args = append(args, "-map", "0:"+strconv.Itoa(in.videoIndex))
	if in.audioIndex >= 0 {
		args = append(args, "-map", "0:"+strconv.Itoa(in.audioIndex))
	}
	// No metadata: a phone's videos say where they were taken.
	args = append(args, "-sn", "-dn", "-map_metadata", "-1", "-map_chapters", "-1")
	if p.Mode == "full" {
		var f []string
		if in.interlaced {
			f = append(f, "bwdif=mode=send_frame")
		}
		f = append(f, fmt.Sprintf("scale=%d:%d:flags=lanczos", p.Width, p.Height), "setsar=1")
		if in.HDR != "" {
			f = append(f, toSDR)
		} else {
			f = append(f, "format=yuv420p")
		}
		preset := "fast"
		if min(p.Width, p.Height) > 1440 {
			preset = "veryfast" // 4K: twice as fast, for a slightly larger file
		}
		args = append(args, "-vf", strings.Join(f, ","), "-c:v", "libx264", "-preset", preset, "-crf", "20", "-profile:v", "high",
			"-force_key_frames", "expr:gte(t,n_forced*2)", // players of the other qualities can change every few seconds
			"-threads", strconv.Itoa(threads))
		if in.HDR != "" {
			args = append(args, "-color_primaries", "bt709", "-color_trc", "bt709", "-colorspace", "bt709")
		}
		if in.FPS > 61 {
			args = append(args, "-r", "60")
		}
	} else {
		args = append(args, "-c:v", "copy")
	}
	if in.audioIndex >= 0 {
		if p.Audio == "AAC" && in.audioCodec != "aac" || trim != nil {
			args = append(args, "-c:a", "aac", "-b:a", "192k", "-ac", strconv.Itoa(min(2, in.Channels)))
		} else {
			args = append(args, "-c:a", "copy")
		}
	}
	return append(args, "-max_muxing_queue_size", "4096", "-movflags", "+faststart", "-f", "mp4", "file:"+dst)
}

// convert makes dst from src, telling how far it is.
func convert(ctx context.Context, in *Info, p *Plan, trim *Trim, src, dst string, threads int, tell func(Progress)) error {
	return run(ctx, convertArgs(in, p, trim, src, dst, threads), trim.length(in.Duration), tell)
}

// run runs ffmpeg. Not with nice: on a Mac, low-priority work goes to the slow cores, and takes three times as long. The
// container's cpu_shares let other apps go first instead.
func run(ctx context.Context, args []string, duration float64, tell func(Progress)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	errText := &tail{max: 2000}
	cmd.Stderr = errText
	if err := cmd.Start(); err != nil {
		return err
	}
	readProgress(out, duration, tell)
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("converting it didn't work: %s", lastLine(errText.String(), err))
	}
	return nil
}

// readProgress reads ffmpeg's -progress output: blocks of key=value lines, each ending with a progress= line.
func readProgress(r io.Reader, duration float64, tell func(Progress)) {
	var p Progress
	var at float64
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		k, v, _ := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		v = strings.TrimSpace(v)
		switch k {
		case "fps":
			p.FPS = number(v)
		case "total_size":
			p.Size = int64(number(v))
		case "speed":
			p.Speed = number(strings.TrimSuffix(v, "x"))
		case "out_time_us":
			if t := number(v) / 1e6; t > at {
				at = t
			}
		case "progress":
			if duration > 0 {
				p.Percent = min(100, at*100/duration)
				p.Left = 0
				if p.Speed > 0 {
					p.Left = max(0, (duration-at)/p.Speed)
				}
			}
			if v == "end" {
				p.Percent, p.Left = 100, 0
			}
			tell(p)
		}
	}
	_, _ = io.Copy(io.Discard, r)
}

// picture saves the frame at a time as a JPEG.
func picture(ctx context.Context, in *Info, src, dst string, at float64) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	f := "scale=640:-2"
	if in.HDR != "" {
		f += "," + toSDR
	}
	args := append([]string{"-hide_banner", "-nostdin", "-y", "-v", "error", "-ss", strconv.FormatFloat(max(0, at), 'f', 2, 64)}, inputArgs(src)...)
	args = append(args, "-map", "0:"+strconv.Itoa(max(0, in.videoIndex)), "-frames:v", "1", "-vf", f, "-q:v", "4", "-f", "image2", "-update", "1", "file:"+dst)
	if out, err := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%s", lastLine(string(out), err))
	}
	return nil
}

func lastLine(s string, err error) string {
	lines := slices.DeleteFunc(strings.Split(s, "\n"), func(l string) bool { return strings.TrimSpace(l) == "" })
	if len(lines) == 0 {
		return err.Error()
	}
	return strings.TrimSpace(lines[len(lines)-1])
}

// tail keeps the end of what's written to it.
type tail struct {
	b   []byte
	max int
}

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = append([]byte(nil), t.b[len(t.b)-t.max:]...)
	}
	return len(p), nil
}

func (t *tail) String() string { return string(t.b) }
