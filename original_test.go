package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func init() { findFilters() } // as main does: not every ffmpeg can turn HDR into ordinary colors

func TestCodecString(t *testing.T) {
	for want, b := range map[string][]byte{
		"hvc1.1.6.L93.B0":    {1, 1, 0x60, 0, 0, 0, 0xb0, 0, 0, 0, 0, 0, 93},
		"hvc1.2.4.H153.B0.2": {1, 0x22, 0x20, 0, 0, 0, 0xb0, 2, 0, 0, 0, 0, 153},
		"av01.0.13M.10":      {0x81, 13, 0x4c, 0},
		"av01.0.08M.08":      {0x81, 8, 0x0c, 0},
	} {
		if got := codecString(want[:4], b); got != want {
			t.Errorf("%s, not %s", got, want)
		}
	}
	for _, b := range [][]byte{nil, {1}, {0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}} {
		if codecString("hvc1", b)+codecString("av01", b) != "" {
			t.Error("read from nothing", b)
		}
	}
}

func TestOriginal(t *testing.T) {
	t.Parallel()
	s, end := open(t, t.TempDir())
	defer end()
	s.do("alice", "GET", "/api/all", nil, nil)
	hevc := clipOf(t, "phone.mov", "-t", "4", "-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=error", "-pix_fmt", "yuv420p10le", "-vf", "setparams=color_trc=arib-std-b67:color_primaries=bt2020:colorspace=bt2020nc", "-c:a", "ac3")
	ready := func(id string) Video {
		t.Helper()
		v := s.until(id, func(v Video) bool { return v.Status == Ready || v.Status == Failed })
		if v.Status != Ready {
			t.Fatal(v.Error)
		}
		return v
	}
	has := func(id, name string) bool { _, err := os.Stat(s.lib.path(id, name)); return err == nil }

	id := s.upload("alice", "phone.mov", hevc, `,"keepOriginal":true,"one":true`)
	v := ready(id)
	o := v.Original
	if o == nil || o.Video != "HEVC (H.265)" || o.Bits != 10 || o.HDR != "HLG" || o.Width != 640 || !strings.HasPrefix(o.Type, `video/mp4; codecs="hvc1.2.4.L`) || v.HasSource || v.Result.Video != "H.264" {
		t.Fatalf("%+v %+v", v, o)
	}
	if in, err := probe(t.Context(), s.lib.path(id, "original.mp4"), "x.mp4"); err != nil || in.audioCodec != "aac" || in.Duration < 3.8 {
		t.Errorf("%+v %v", in, err)
	}
	for who, want := range map[string]int{"alice": 200, "bob": 200, "": 401} {
		if c := s.do(who, "GET", "/media/"+id+"/original.mp4", nil, nil); c != want {
			t.Errorf("%q gets %d", who, c)
		}
	}
	s.must("alice", "PATCH", "/api/videos/"+id, `{"only":["alice"],"title":"x"}`, 200, nil)
	if c := s.do("bob", "GET", "/media/"+id+"/original.mp4", nil, nil); c != 404 {
		t.Error("someone who may not watch gets", c)
	}
	var sh struct{ Share struct{ Token string } }
	s.must("alice", "POST", "/api/videos/"+id+"/share", `{}`, 200, &sh)
	if c := s.do("", "GET", "/s/"+sh.Share.Token+"/"+id+"/original.mp4", nil, nil); c != 200 {
		t.Error("the link gives", c)
	}

	// A part can't be cut out of it, but the whole comes back with it.
	s.must("alice", "POST", "/api/videos/"+id+"/trim", `{"from":1,"to":3}`, 200, nil)
	if v = ready(id); v.Original != nil || has(id, "original.mp4") || v.Result.Duration > 2.3 {
		t.Errorf("trimmed: %+v", v.Original)
	}
	s.must("alice", "POST", "/api/videos/"+id+"/trim", `{"from":0,"to":0}`, 200, nil)
	if v = ready(id); v.Original == nil || v.Original.HDR != "HLG" || v.Result.Duration < 3.8 {
		t.Errorf("whole again: %+v", v.Original)
	}
	s.must("alice", "DELETE", "/api/videos/"+id+"/source", "", 200, nil)

	// It's as good as the uploaded file for converting again; a smaller size leaves it out.
	s.must("alice", "POST", "/api/videos/"+id+"/convert", `{"maxShort":0}`, 200, nil)
	if v = ready(id); v.Original == nil || v.Source.Video != "HEVC (H.265)" || v.HasSource && !v.KeepSource {
		t.Errorf("%+v", v)
	}
	s.must("alice", "DELETE", "/api/videos/"+id+"/original", "", 200, nil)
	if x, _ := s.lib.Get(id); x.Original != nil || has(id, "original.mp4") || !has(id, "video.mp4") {
		t.Error("it's still there")
	}

	// Not asked for, or nothing to gain.
	if v = ready(s.upload("alice", "again.mov", hevc, `,"one":true`)); v.Original != nil {
		t.Error("kept without asking")
	}
	if v = ready(s.upload("alice", "h.mp4", clipOf(t, "h.mp4", "-t", "2", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac"), `,"keepOriginal":true,"one":true`)); v.Original != nil {
		t.Error("kept twice")
	}
	v = ready(s.upload("alice", "av1.mkv", clipOf(t, "a.mkv", "-t", "2", "-c:v", "libsvtav1", "-preset", "12", "-pix_fmt", "yuv420p", "-c:a", "libopus"), `,"keepOriginal":true,"one":true`))
	if v.Original == nil || !strings.HasPrefix(v.Original.Type, `video/mp4; codecs="av01.0.`) {
		b, _ := json.Marshal(v.Original)
		t.Errorf("AV1: %s", b)
	}
}
