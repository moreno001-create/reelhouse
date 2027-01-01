package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// OBS (or another program that streams) sends its picture over RTMP, the way it does to Twitch or YouTube. Only what
// that needs is here: someone who has a key can publish, nothing can be played or asked for. The sound and picture are
// passed on as they come, in FLV, which is what RTMP carries.

// OBS is how someone's streams from OBS are shown: OBS itself only sends a key.
type OBS struct {
	Hash    string    `json:"hash"` // of the key, which is shown once
	Title   string    `json:"title"`
	Record  bool      `json:"record"`
	Private bool      `json:"private"`
	Only    []string  `json:"only,omitempty"`
	Seen    time.Time `json:"seen"` // when they last opened Reelhouse
	off     time.Time // an admin ended it: not again until then
}

// obsKeep is how long a key works without its owner opening Reelhouse: who lost their account loses this too.
const obsKeep = 30 * 24 * time.Hour

func hashKey(key string) string { b := sha256.Sum256([]byte(key)); return hex.EncodeToString(b[:]) }

func (s *Server) getOBS(w http.ResponseWriter, _ *http.Request, p Person) error {
	l := s.lib
	out := map[string]any{"address": l.obsAddress, "set": false, "record": true}
	l.mu.Lock()
	if o := l.member(p).OBS; o != nil {
		out = map[string]any{"address": l.obsAddress, "set": true, "title": o.Title, "record": o.Record, "private": o.Private, "only": o.Only}
	}
	l.mu.Unlock()
	reply(w, http.StatusOK, out)
	return nil
}

func (s *Server) setOBS(w http.ResponseWriter, r *http.Request, p Person) error {
	var in struct {
		Title   string
		Record  bool
		Private bool
		Only    []string
		New     bool // another key; the one before stops working
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	l := s.lib
	if l.obsAddress == "" {
		return errNotFound
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	only := l.known(in.Only)
	if len(in.Only) > 0 && len(only) == 0 {
		return errNobody
	}
	m := l.member(p)
	o := &OBS{Title: strings.TrimSpace(clip(in.Title, 200)), Record: in.Record, Private: in.Private, Only: only, Seen: time.Now()}
	out := map[string]any{}
	if m.OBS != nil {
		o.Hash, o.off = m.OBS.Hash, m.OBS.off
	}
	if in.New || o.Hash == "" {
		key := strings.ToLower(rand.Text())
		o.Hash, out["key"] = hashKey(key), key
	}
	m.OBS = o
	l.savePeople()
	reply(w, http.StatusOK, out)
	return nil
}

func (s *Server) dropOBS(w http.ResponseWriter, _ *http.Request, p Person) error {
	l := s.lib
	l.mu.Lock()
	l.member(p).OBS = nil
	l.savePeople()
	x := l.obsLive(p.Name)
	l.mu.Unlock()
	if x != nil {
		l.endLive(x)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// obsLive is what someone sends with OBS now (called with the lock held).
func (l *Library) obsLive(name string) *Live {
	for _, x := range l.lives {
		if x.OBS && x.Owner == name {
			return x
		}
	}
	return nil
}

// obsOwner finds whose key it is.
func (l *Library) obsOwner(key string) (string, error) {
	h := hashKey(key)
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, m := range l.people {
		if m.OBS == nil || m.OBS.Hash != h {
			continue
		}
		if time.Since(m.OBS.Seen) > obsKeep {
			return "", errors.New("its owner hasn't opened Reelhouse for 30 days")
		}
		if time.Now().Before(m.OBS.off) {
			return "", errors.New("an admin ended the stream")
		}
		if x := l.obsLive(m.Name); x != nil && x.on && time.Since(x.last) < 5*time.Second {
			return "", errors.New("this key is streaming already")
		}
		return m.Name, nil
	}
	return "", errors.New("the key isn't known")
}

const maxCalls = 12 // at once, with and without a key

// ServeRTMP takes calls until the listener is closed.
func (l *Library) ServeRTMP(ln net.Listener) {
	var calls atomic.Int32
	for {
		c, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		if calls.Add(1) > maxCalls {
			calls.Add(-1)
			c.Close()
			continue
		}
		go func() {
			defer calls.Add(-1)
			defer c.Close()
			k := &call{lib: l, c: c, r: newReader(c), size: 128, parts: map[uint32]*part{}}
			err := k.talk()
			if x := k.live; x != nil {
				x.feed.Lock()
				if x.from == c { // it may be back in a moment, over another line
					l.mu.Lock()
					x.on = false
					l.mu.Unlock()
				}
				x.feed.Unlock()
			}
			if k.owner != "" || !errors.Is(err, io.EOF) {
				log.Printf("OBS from %s (%s): %v", c.RemoteAddr(), k.owner, err)
			}
		}()
	}
}

// part is one of the threads messages come in: each is cut in pieces, and the pieces of several are mixed.
type part struct {
	time, delta, length uint32
	kind                byte
	far                 bool // its time didn't fit in three bytes
	got                 []byte
}

type call struct {
	lib    *Library
	c      net.Conn
	r      *bufio.Reader
	size   int // of the pieces that come in
	parts  map[uint32]*part
	read   uint64
	told   uint64
	every  uint64 // how often it wants to hear how much came in
	owner  string
	meta   []byte // what comes first: about the stream, and the codecs' settings
	about  about
	vhead  []byte
	ahead  []byte
	live   *Live
	offset int64 // from its times to the live stream's
}

type about struct{ width, height, fps, rate float64 }

var errStopped = errors.New("stopped by who sends it")

func (k *call) talk() error {
	_ = k.c.SetDeadline(time.Now().Add(15 * time.Second)) // until there's a key
	hello := make([]byte, 1537)
	if _, err := io.ReadFull(k.r, hello); err != nil {
		return err
	}
	if hello[0] != 3 {
		return errors.New("not RTMP")
	}
	answer := make([]byte, 1+1536+1536)
	answer[0] = 3
	_, _ = rand.Read(answer[9:1537])
	copy(answer[1537:], hello[1:])
	if _, err := k.c.Write(answer); err != nil {
		return err
	}
	if _, err := io.ReadFull(k.r, hello[:1536]); err != nil {
		return err
	}
	for {
		if k.owner != "" {
			_ = k.c.SetDeadline(time.Now().Add(20 * time.Second))
		}
		p, err := k.piece()
		if err != nil {
			return err
		}
		if p == nil {
			continue
		}
		b := p.got
		p.got = nil
		if err := k.message(p.kind, p.time, b); err != nil {
			if x := k.live; errors.Is(err, errStopped) && x != nil {
				x.feed.Lock()
				mine := x.from == k.c
				x.feed.Unlock()
				if mine {
					k.lib.endLive(x)
				}
			}
			return err
		}
	}
}

// piece reads a piece, and gives the thread when that made its message whole.
func (k *call) piece() (*part, error) {
	first, err := k.r.ReadByte()
	if err != nil {
		return nil, err
	}
	id, form, b := uint32(first&63), first>>6, make([]byte, 11)
	k.read++
	take := func(n int) error { _, err := io.ReadFull(k.r, b[:n]); k.read += uint64(n); return err }
	switch id {
	case 0:
		if err := take(1); err != nil {
			return nil, err
		}
		id = 64 + uint32(b[0])
	case 1:
		if err := take(2); err != nil {
			return nil, err
		}
		id = 64 + uint32(b[0]) + uint32(b[1])<<8
	}
	p := k.parts[id]
	if p == nil {
		if form != 0 && form != 1 || len(k.parts) >= 32 { // some begin with the second form
			return nil, errors.New("not RTMP: a message without a beginning")
		}
		p = &part{}
		k.parts[id] = p
	}
	if form < 3 {
		if len(p.got) > 0 {
			return nil, errors.New("not RTMP: a message in a message")
		}
		if err := take([]int{11, 7, 3}[form]); err != nil {
			return nil, err
		}
		t := uint32(b[0])<<16 | uint32(b[1])<<8 | uint32(b[2])
		if form < 2 {
			p.length, p.kind = uint32(b[3])<<16|uint32(b[4])<<8|uint32(b[5]), b[6]
		}
		p.far = t == 0xffffff
		if p.far {
			if err := take(4); err != nil {
				return nil, err
			}
			t = binary.BigEndian.Uint32(b)
		}
		if form == 0 {
			p.time, p.delta = t, 0
		} else {
			p.delta = t
			p.time += t
		}
	} else {
		if p.far {
			if err := take(4); err != nil {
				return nil, err
			}
		}
		if len(p.got) == 0 {
			p.time += p.delta
		}
	}
	if k.owner == "" && p.length > 64<<10 {
		return nil, errors.New("too much without a key")
	}
	n, have := min(k.size, int(p.length)-len(p.got)), len(p.got)
	p.got = slices.Grow(p.got, n)[:have+n]
	if _, err := io.ReadFull(k.r, p.got[have:]); err != nil {
		return nil, err
	}
	k.read += uint64(n)
	// Only when it asked for this: what it hasn't read when it stops would wipe out its goodbye.
	if k.every > 0 && k.read-k.told > k.every {
		k.told = k.read
		if err := k.send(2, 3, 0, binary.BigEndian.AppendUint32(nil, uint32(k.read))); err != nil {
			return nil, err
		}
	}
	if len(p.got) < int(p.length) {
		return nil, nil
	}
	return p, nil
}

// send sends a message in one piece: they're all short.
func (k *call) send(thread, kind byte, stream uint32, b []byte) error {
	n := len(b)
	out := []byte{thread, 0, 0, 0, byte(n >> 16), byte(n >> 8), byte(n), kind}
	out = binary.LittleEndian.AppendUint32(out, stream)
	_, err := k.c.Write(append(out, b...))
	return err
}

func (k *call) message(kind byte, t uint32, b []byte) error {
	switch kind {
	case 1: // how large the pieces are from now on
		if len(b) < 4 {
			return errors.New("not RTMP")
		}
		n := binary.BigEndian.Uint32(b)
		if n < 1 || n > 1<<24 {
			return errors.New("not RTMP: pieces of no size")
		}
		k.size = int(n)
	case 5:
		if len(b) >= 4 {
			k.every = max(1<<20, uint64(binary.BigEndian.Uint32(b)))
		}
	case 20, 17:
		if kind == 17 && len(b) > 0 {
			b = b[1:]
		}
		return k.command(b)
	case 18, 15:
		if kind == 15 && len(b) > 0 {
			b = b[1:]
		}
		if k.owner != "" && k.live == nil {
			k.metadata(b)
		}
	case 8, 9:
		if k.owner == "" {
			return errors.New("a picture without a key")
		}
		if len(b) > 0 {
			return k.media(kind, t, b)
		}
	}
	return nil
}

func (k *call) command(b []byte) error {
	in := amfRead(b)
	if len(in) < 2 {
		return errors.New("not RTMP: a command that can't be read")
	}
	name, _ := in[0].(string)
	n, _ := in[1].(float64)
	switch name {
	case "connect":
		for _, x := range []struct {
			kind byte
			b    []byte
		}{{5, binary.BigEndian.AppendUint32(nil, 5<<20)}, {6, append(binary.BigEndian.AppendUint32(nil, 5<<20), 2)}, {1, binary.BigEndian.AppendUint32(nil, 4096)}} {
			if err := k.send(2, x.kind, 0, x.b); err != nil {
				return err
			}
		}
		return k.send(3, 20, 0, amf("_result", n, fields{{"fmsVer", "FMS/3,0,1,123"}, {"capabilities", 31.0}},
			fields{{"level", "status"}, {"code", "NetConnection.Connect.Success"}, {"description", "Connected."}, {"objectEncoding", 0.0}}))
	case "createStream":
		return k.send(3, 20, 0, amf("_result", n, nil, 1.0))
	case "releaseStream", "FCPublish":
		return k.send(3, 20, 0, amf("_result", n, nil, nil))
	case "publish":
		if k.owner != "" {
			return errors.New("it publishes twice")
		}
		key := ""
		if len(in) > 3 {
			key, _ = in[3].(string)
		}
		key, _, _ = strings.Cut(strings.TrimSpace(key), "?")
		owner, err := k.lib.obsOwner(key)
		if err != nil {
			_ = k.send(3, 20, 1, amf("onStatus", 0.0, nil, fields{{"level", "error"}, {"code", "NetStream.Publish.BadName"}, {"description", "Not taken: " + err.Error() + "."}}))
			time.Sleep(300 * time.Millisecond) // so it gets there before the line closes
			return err
		}
		k.owner = owner
		return k.send(3, 20, 1, amf("onStatus", 0.0, nil, fields{{"level", "status"}, {"code", "NetStream.Publish.Start"}, {"description", "Go ahead."}}))
	case "FCUnpublish", "deleteStream", "closeStream":
		if k.owner != "" {
			return errStopped
		}
	case "play", "play2":
		return errors.New("it wants to watch, which isn't possible here")
	}
	return nil
}

func (k *call) metadata(b []byte) {
	in := amfRead(b)
	if len(in) > 0 && in[0] == "@setDataFrame" {
		b, in = b[3+len("@setDataFrame"):], in[1:]
	}
	if len(in) < 2 || in[0] != "onMetaData" {
		return
	}
	k.meta = b
	m, _ := in[1].(map[string]any)
	num := func(name string) float64 {
		if n, _ := m[name].(float64); n > 0 && n < 1e6 {
			return n
		}
		return 0
	}
	k.about = about{num("width"), num("height"), num("framerate"), num("videodatarate")}
}

// media passes on sound and picture. A stream begins with the first whole picture.
func (k *call) media(kind byte, t uint32, b []byte) error {
	video := kind == 9
	head, whole := false, false
	if video {
		if b[0]&0x80 != 0 { // the newer way, for codecs that Flash never had
			if len(b) < 5 {
				return errors.New("a picture that can't be read")
			}
			if c := string(b[1:5]); c != "hvc1" && c != "av01" && c != "avc1" {
				return fmt.Errorf("pictures in %q can't be shown: choose H.264 in OBS", c)
			}
			head, whole = b[0]&15 == 0, b[0]>>4&7 == 1
		} else {
			if b[0]&15 != 7 || len(b) < 5 {
				return errors.New("this kind of picture can't be shown: choose H.264 in OBS")
			}
			head, whole = b[1] == 0, b[0]>>4 == 1
		}
	} else {
		head = b[0]>>4 == 10 && len(b) > 1 && b[1] == 0
	}
	if head {
		before := &k.ahead
		if video {
			before = &k.vhead
		}
		if k.live == nil {
			*before = b
		} else if !bytes.Equal(*before, b) {
			return errors.New("the picture or sound was set up differently halfway")
		}
		return nil
	}
	if k.live == nil {
		if !video || !whole || k.vhead == nil {
			return nil
		}
		if err := k.begin(t); err != nil {
			return err
		}
	}
	return k.lib.feedOBS(k, tag(kind, k.at(t), b), k.at(t))
}

func (k *call) at(t uint32) int64 { return max(0, int64(t)+k.offset) }

// tag is a message as it's in an FLV file.
func tag(kind byte, t int64, b []byte) []byte {
	n := len(b)
	out := make([]byte, 0, n+15)
	out = append(out, kind, byte(n>>16), byte(n>>8), byte(n), byte(t>>16), byte(t>>8), byte(t), byte(t>>24), 0, 0, 0)
	out = append(out, b...)
	return binary.BigEndian.AppendUint32(out, uint32(n+11))
}

// begin starts a stream, or goes on with the one that was cut off a moment ago.
func (k *call) begin(t uint32) error {
	l := k.lib
	l.mu.Lock()
	old := l.obsLive(k.owner)
	l.mu.Unlock()
	if old != nil {
		old.feed.Lock()
		if !old.closed && bytes.Equal(old.vhead, k.vhead) && bytes.Equal(old.ahead, k.ahead) {
			l.mu.Lock()
			old.on = true
			l.mu.Unlock()
			k.offset = old.at + 40 - int64(t) // right after the last picture, without a hole
			if old.from != nil {
				old.from.Close()
			}
			old.from, k.live = k.c, old
			old.feed.Unlock()
			return nil
		}
		old.feed.Unlock()
		l.endLive(old)
	}
	k.offset = -int64(t)
	l.mu.Lock()
	m := l.people[k.owner]
	if m == nil || m.OBS == nil {
		l.mu.Unlock()
		return errors.New("the key was taken away")
	}
	o := *m.OBS
	x := newLive(Person{Name: m.Name, Shown: m.Shown}, o.Title, o.Record, o.Private, o.Only)
	l.mu.Unlock()
	x.OBS, x.on, x.from, x.vhead, x.ahead = true, true, k.c, k.vhead, k.ahead
	x.Width, x.Height = int(k.about.width), int(k.about.height)
	x.plan = k.plan()
	if err := l.beginLive(x); err != nil {
		return err
	}
	k.live = x
	start := []byte{'F', 'L', 'V', 1, 1, 0, 0, 0, 9, 0, 0, 0, 0}
	if k.ahead != nil {
		start[4] |= 4
	}
	if k.meta != nil {
		start = append(start, tag(18, 0, k.meta)...)
	}
	start = append(start, tag(9, 0, k.vhead)...)
	if k.ahead != nil {
		start = append(start, tag(8, 0, k.ahead)...)
	}
	return l.feedOBS(k, start, 0)
}

func (l *Library) feedOBS(k *call, b []byte, at int64) error {
	x := k.live
	x.feed.Lock()
	defer x.feed.Unlock()
	if x.from != k.c {
		return errors.New("it goes on over another line")
	}
	x.at = max(x.at, at)
	return l.feedLive(x, b)
}

// plan says how a stream is shown. H.264 that browsers play is passed on as it is, whatever its size; above 1080p there's
// a smaller one next to it, for phones and slow lines. HEVC
// and AV1 have one next to them too, for the devices that don't play those.
func (k *call) plan() *livePlan {
	w, h := liveSize(int(k.about.width), int(k.about.height))
	p := &livePlan{sound: k.ahead != nil, width: w, height: h, rate: int(k.about.rate * 1000), fps: k.about.fps}
	if b := k.vhead; b[0]&0x80 == 0 && len(b) > 8 && b[5] == 1 && slices.Contains([]byte{66, 77, 100}, b[6]) {
		p.whole, p.codec = true, fmt.Sprintf("avc1.%X", b[6:9])
		p.both = k.about.width > 0 && min(k.about.width, k.about.height) > liveShort
	}
	if b := k.vhead; b[0]&0x80 != 0 && len(b) > 5 && k.about.width > 0 { // for the devices that play it, with H.264 for the others
		if name := string(b[1:5]); name != "avc1" {
			if c := codecString(name, b[5:]); c != "" {
				p.whole, p.both, p.name, p.codec = true, true, name, c
			}
		}
	}
	return p
}

// ---- the way RTMP writes values (AMF0)

type field struct {
	name  string
	value any
}
type fields []field

func amf(values ...any) (b []byte) {
	text := func(s string) { b = binary.BigEndian.AppendUint16(b, uint16(len(s))); b = append(b, s...) }
	for _, v := range values {
		switch v := v.(type) {
		case string:
			b = append(b, 2)
			text(v)
		case float64:
			b = binary.BigEndian.AppendUint64(append(b, 0), math.Float64bits(v))
		case fields:
			b = append(b, 3)
			for _, f := range v {
				text(f.name)
				b = append(b, amf(f.value)...)
			}
			b = append(b, 0, 0, 9)
		default:
			b = append(b, 5)
		}
	}
	return b
}

// amfRead reads values as far as they can be read.
func amfRead(b []byte) (out []any) {
	for len(b) > 0 && len(out) < 100 {
		v, rest, ok := amfOne(b, 0)
		if !ok {
			break
		}
		out, b = append(out, v), rest
	}
	return out
}

func amfOne(b []byte, deep int) (any, []byte, bool) {
	if len(b) == 0 || deep > 6 {
		return nil, nil, false
	}
	kind, b := b[0], b[1:]
	need := func(n int) bool { return len(b) >= n }
	switch kind {
	case 0:
		if !need(8) {
			return nil, nil, false
		}
		return math.Float64frombits(binary.BigEndian.Uint64(b)), b[8:], true
	case 1:
		if !need(1) {
			return nil, nil, false
		}
		return b[0] != 0, b[1:], true
	case 2:
		if !need(2) || !need(2+int(binary.BigEndian.Uint16(b))) {
			return nil, nil, false
		}
		n := 2 + int(binary.BigEndian.Uint16(b))
		return string(b[2:n]), b[n:], true
	case 12:
		if !need(4) || uint64(len(b)) < 4+uint64(binary.BigEndian.Uint32(b)) {
			return nil, nil, false
		}
		n := 4 + int(binary.BigEndian.Uint32(b))
		return string(b[4:n]), b[n:], true
	case 5, 6:
		return nil, b, true
	case 11:
		if !need(10) {
			return nil, nil, false
		}
		return nil, b[10:], true
	case 3, 8:
		if kind == 8 {
			if !need(4) {
				return nil, nil, false
			}
			b = b[4:]
		}
		m := map[string]any{}
		for {
			if len(b) < 3 {
				return m, nil, kind == 8 // some leave out the end of the last list
			}
			n := 2 + int(binary.BigEndian.Uint16(b))
			if n == 2 && b[2] == 9 {
				return m, b[3:], true
			}
			if len(b) < n {
				return nil, nil, false
			}
			name := string(b[2:n])
			v, rest, ok := amfOne(b[n:], deep+1)
			if !ok {
				return nil, nil, false
			}
			m[name], b = v, rest
		}
	case 10:
		if !need(4) {
			return nil, nil, false
		}
		n := binary.BigEndian.Uint32(b)
		b = b[4:]
		for range n {
			_, rest, ok := amfOne(b, deep+1)
			if !ok {
				return nil, nil, false
			}
			b = rest
		}
		return nil, b, true
	}
	return nil, nil, false
}

func newReader(c net.Conn) *bufio.Reader { return bufio.NewReaderSize(c, 64<<10) }
