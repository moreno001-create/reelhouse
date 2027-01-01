package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"math/bits"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
)

// Original is a video as it was uploaded, for the devices that play HEVC or AV1: the same picture, in an MP4 that browsers
// open. The converted one is for all the others.
type Original struct {
	Video   string  `json:"video"`
	Type    string  `json:"type"` // for asking a browser whether it plays it
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	FPS     float64 `json:"fps"`
	Bits    int     `json:"bits"`
	HDR     string  `json:"hdr,omitempty"`
	Size    int64   `json:"size"`
	Bitrate int64   `json:"bitrate"`
	Version string  `json:"version"`
}

// worthKeeping says whether an uploaded file has something to offer next to the converted one. Someone who chose a
// smaller picture wants less, and a part of a video can't be cut out without converting it.
func worthKeeping(in *Info, p *Plan, maxShort int, trim *Trim) bool {
	return in != nil && p.Mode == "full" && trim == nil && !in.interlaced && (in.videoCodec == "hevc" || in.videoCodec == "av1") &&
		(maxShort == 0 || min(in.Width, in.Height) <= maxShort)
}

// makeOriginal copies the picture out of src, in a moment. Without it the video still plays, so nil is all that's said of trouble.
func (l *Library) makeOriginal(ctx context.Context, id string, in *Info, p *Plan, src string) *Original {
	if free := freeSpace(l.dir); free < l.minFree+in.Size {
		log.Printf("%s: there isn't enough room to keep the original quality", id)
		return nil
	}
	part := l.path(id, "original-new.mp4")
	args := convertArgs(in, &Plan{Mode: "copy", Audio: p.Audio}, nil, src, part, 0)
	if in.videoCodec == "hevc" { // Apple's players want it called this
		args = slices.Insert(args, len(args)-1, "-tag:v", "hvc1")
	}
	fail := func(err error) *Original {
		_ = os.Remove(part)
		if ctx.Err() == nil {
			log.Printf("%s: the original quality can't be kept: %v", id, err)
		}
		return nil
	}
	if out, err := exec.CommandContext(ctx, "ffmpeg", withoutProgress(args)...).CombinedOutput(); err != nil {
		return fail(errors.New(lastLine(string(out), err)))
	}
	r, err := probe(ctx, part, "original.mp4")
	if err != nil {
		return fail(err)
	}
	codec, err := codecOf(part)
	if err != nil {
		return fail(err)
	}
	if err := os.Rename(part, l.path(id, "original.mp4")); err != nil {
		return fail(err)
	}
	return &Original{Video: r.Video, Type: `video/mp4; codecs="` + codec + `"`, Width: r.Width, Height: r.Height, FPS: r.FPS, Bits: r.Bits, HDR: r.HDR, Size: r.Size, Bitrate: r.Bitrate, Version: newID()}
}

func withoutProgress(args []string) []string {
	if i := slices.Index(args, "-progress"); i >= 0 {
		return slices.Delete(slices.Clone(args), i, i+2)
	}
	return args
}

// codecOf reads what a browser needs to know of an MP4's picture: its description is at the start of the file.
func codecOf(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 32<<20))
	if err != nil {
		return "", err
	}
	if i := bytes.Index(b, []byte("mdat")); i > 0 {
		b = b[:i]
	}
	for box, name := range map[string]string{"hvcC": "hvc1", "av1C": "av01"} {
		if i := bytes.Index(b, []byte(box)); i > 0 {
			if c := codecString(name, b[i+4:]); c != "" {
				return c, nil
			}
		}
	}
	return "", errors.New("its codec isn't described")
}

// codecString writes a codec's settings the way browsers name them: hvc1.2.4.L153.B0, or av01.0.13M.10.
func codecString(name string, b []byte) string {
	switch {
	case name == "hvc1" && len(b) >= 13 && b[0] == 1:
		out := "hvc1." + []string{"", "A", "B", "C"}[b[1]>>6] + strconv.Itoa(int(b[1]&31)) + "." + strings.ToUpper(strconv.FormatUint(uint64(bits.Reverse32(binary.BigEndian.Uint32(b[2:]))), 16))
		tier := "L"
		if b[1]&32 != 0 {
			tier = "H"
		}
		out += "." + tier + strconv.Itoa(int(b[12]))
		rest := b[6:12]
		for len(rest) > 0 && rest[len(rest)-1] == 0 {
			rest = rest[:len(rest)-1]
		}
		for _, x := range rest {
			out += fmt.Sprintf(".%X", x)
		}
		return out
	case name == "av01" && len(b) >= 4 && b[0] == 0x81:
		tier, depth := "M", 8
		if b[2]&0x80 != 0 {
			tier = "H"
		}
		if b[2]&0x40 != 0 {
			depth = 10
			if b[2]&0x20 != 0 {
				depth = 12
			}
		}
		return fmt.Sprintf("av01.%d.%02d%s.%02d", b[1]>>5, b[1]&31, tier, depth)
	}
	return ""
}

func (s *Server) originalFile(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.watchable(r, p)
	if err != nil || v.Original == nil {
		return errNotFound
	}
	if r.URL.Query().Has("download") {
		attach(w, v.Title+".mp4")
	}
	w.Header().Set("Cache-Control", v.cached("private, no-cache"))
	return s.file(w, r, v.ID, "original.mp4", "video/mp4")
}

func (s *Server) dropOriginal(id string) (Video, error) {
	return s.lib.Change(id, func(v *Video) error {
		if v.Status != Ready {
			return errors.New("the video has to be ready first")
		}
		if err := os.Remove(s.lib.path(id, "original.mp4")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		v.Original, v.KeepOriginal = nil, false
		return nil
	})
}
