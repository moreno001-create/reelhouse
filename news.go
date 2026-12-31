package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// News is what happened that someone may want to know: it's listed on the page, and sent to the devices they turned
// notifications on for (Web Push: the browser's maker passes it on, encrypted so that only the device can read it).
type News struct {
	ID   string    `json:"id"`
	Kind string    `json:"kind"`
	Text string    `json:"text"`
	Link string    `json:"link"`
	When time.Time `json:"when"`
	Seen bool      `json:"seen,omitempty"`
}

// Device is a browser that gets notifications.
type Device struct {
	Endpoint string    `json:"endpoint"`
	Key      string    `json:"p256dh"`
	Auth     string    `json:"auth"`
	Added    time.Time `json:"added"`
}

var newsKinds = []string{"new", "comment", "ready", "together", "live"}

const maxNews = 40

// notify tells people about a video: those in to, or everyone who may watch it when to is nil, but never by, who did it
// (called with the lock held). Being an admin doesn't count: they can see a video for chosen people, but aren't told of it.
func (l *Library) notify(v *Video, kind, by, text, link string, to []string) {
	told := false
	for name, m := range l.people {
		if name == by || to != nil && !slices.Contains(to, name) || slices.Contains(m.Quiet, kind) || !v.seenBy(Person{Name: name, Kid: l.isKid(name)}) {
			continue
		}
		n := News{ID: newID(), Kind: kind, Text: text, Link: link, When: time.Now()}
		m.News = append([]News{n}, m.News[:min(len(m.News), maxNews-1)]...)
		told = true
		l.events.SendEach("news", func(p Person) any {
			if p.Name == name && !p.Guest {
				return n
			}
			return nil
		}, nil)
		for _, d := range m.Devices {
			go l.push(name, d, n)
		}
	}
	if told {
		l.savePeople()
	}
}

// arrived gathers new videos for a moment, so that adding many at once is one piece of news (called with the lock held).
func (l *Library) arrived(v *Video) {
	l.fresh = append(l.fresh, v.ID)
	if l.freshTimer != nil {
		l.freshTimer.Stop()
	}
	l.freshTimer = time.AfterFunc(freshWait, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.tellFresh()
	})
}

var freshWait = time.Minute

func (l *Library) tellFresh() {
	byOwner := map[string][]*Video{}
	for _, id := range l.fresh {
		if v := l.videos[id]; v != nil && v.Deleted == nil {
			byOwner[v.Owner] = append(byOwner[v.Owner], v)
		}
	}
	l.fresh = nil
	for owner, all := range byOwner {
		for name := range l.people {
			var list []*Video // the ones this person may watch
			for _, v := range all {
				if name != owner && v.seenBy(Person{Name: name, Kid: l.isKid(name)}) {
					list = append(list, v)
				}
			}
			switch v := (*Video)(nil); len(list) {
			case 0:
			case 1:
				v = list[0]
				l.notify(v, "new", owner, v.OwnerName+" added “"+v.Title+"”", "#/v/"+v.ID, []string{name})
			default:
				v = list[0]
				l.notify(v, "new", owner, fmt.Sprintf("%s added %d videos", v.OwnerName, len(list)), "#/", []string{name})
			}
		}
	}
}

func (s *Server) newsSeen(w http.ResponseWriter, _ *http.Request, p Person) error {
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	m := l.member(p)
	m.News = slices.Clone(m.News)
	for i := range m.News {
		m.News[i].Seen = true
	}
	l.savePeople()
	l.events.SendEach("seen", func(q Person) any {
		if q.Name == p.Name && !q.Guest {
			return map[string]bool{"seen": true}
		}
		return nil
	}, nil)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) newsQuiet(w http.ResponseWriter, r *http.Request, p Person) error {
	var in struct{ Quiet []string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	l.member(p).Quiet = slices.DeleteFunc(slices.Clone(newsKinds), func(k string) bool { return !slices.Contains(in.Quiet, k) })
	l.savePeople()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ---- devices

// pushHosts are the browser makers' services. Nothing is ever sent to another address someone gives.
var pushHosts = []string{"fcm.googleapis.com", "updates.push.services.mozilla.com", ".push.apple.com", ".notify.windows.com"}

func pushable(endpoint string) bool {
	u, err := url.Parse(endpoint)
	return err == nil && len(endpoint) < 2000 && u.Scheme == "https" && u.User == nil && (u.Port() == "" || u.Port() == "443") && slices.ContainsFunc(pushHosts, func(h string) bool {
		return u.Hostname() == h || h[0] == '.' && strings.HasSuffix(u.Hostname(), h)
	})
}

var b64 = base64.RawURLEncoding

func (s *Server) addDevice(w http.ResponseWriter, r *http.Request, p Person) error {
	var d Device
	if err := read(w, r, &d); err != nil {
		return err
	}
	key, err := b64.DecodeString(d.Key)
	if err == nil {
		_, err = ecdh.P256().NewPublicKey(key)
	}
	auth, aerr := b64.DecodeString(d.Auth)
	if err != nil || aerr != nil || len(auth) != 16 || !pushable(d.Endpoint) {
		return errors.New("this browser's notifications aren't supported")
	}
	d.Added = time.Now()
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	m := l.member(p)
	l.forgetDevice(d.Endpoint) // also someone else's, who used this browser before
	m.Devices = append(m.Devices, d)
	if len(m.Devices) > 20 {
		m.Devices = slices.Clone(m.Devices[1:])
	}
	l.savePeople()
	go l.push(p.Name, d, News{ID: newID(), Text: "Notifications are on for this device.", Link: "#/"})
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (l *Library) forgetDevice(endpoint string) {
	for _, m := range l.people {
		m.Devices = slices.DeleteFunc(slices.Clone(m.Devices), func(d Device) bool { return d.Endpoint == endpoint })
	}
}

func (s *Server) dropDevice(w http.ResponseWriter, r *http.Request, p Person) error {
	var d Device
	if err := read(w, r, &d); err != nil {
		return err
	}
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	m := l.member(p)
	m.Devices = slices.DeleteFunc(slices.Clone(m.Devices), func(x Device) bool { return x.Endpoint == d.Endpoint })
	l.savePeople()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// openPushKey is what this server signs its notifications with. A new one would silence every device.
func (l *Library) openPushKey() error {
	path := filepath.Join(l.dir, "push.key")
	b, err := os.ReadFile(path)
	if err == nil {
		l.pushKey, err = ecdsa.ParseRawPrivateKey(elliptic.P256(), b)
		return err
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if l.pushKey, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		return err
	}
	if b, err = l.pushKey.Bytes(); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func (l *Library) pushPublic() string {
	b, err := l.pushKey.PublicKey.Bytes()
	if err != nil {
		return ""
	}
	return b64.EncodeToString(b)
}

// seal encrypts a message for a device (RFC 8291, aes128gcm).
func seal(msg, device, auth []byte, mine *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	theirs, err := ecdh.P256().NewPublicKey(device)
	if err != nil {
		return nil, err
	}
	shared, err := mine.ECDH(theirs)
	if err != nil {
		return nil, err
	}
	me := mine.PublicKey().Bytes()
	ikm, err := hkdf.Key(sha256.New, shared, auth, "WebPush: info\x00"+string(device)+string(me), 32)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	out := binary.BigEndian.AppendUint32(slices.Clone(salt), 4096)
	out = append(append(out, byte(len(me))), me...)
	return gcm.Seal(out, nonce, append(slices.Clone(msg), 2), nil), nil
}

// ticket says to a push service who is sending (RFC 8292).
func (l *Library) ticket(endpoint string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	claims, _ := json.Marshal(map[string]any{"aud": u.Scheme + "://" + u.Host, "exp": time.Now().Add(12 * time.Hour).Unix(), "sub": "https://github.com/moreno001-create/reelhouse"})
	text := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(claims)
	sum := sha256.Sum256([]byte(text))
	r, s, err := ecdsa.Sign(rand.Reader, l.pushKey, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return "vapid t=" + text + "." + b64.EncodeToString(sig) + ", k=" + l.pushPublic(), nil
}

var pushClient = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (l *Library) push(name string, d Device, n News) {
	err := func() error {
		if !pushable(d.Endpoint) {
			return errors.New("not a push service")
		}
		device, err := b64.DecodeString(d.Key)
		if err != nil {
			return err
		}
		auth, err := b64.DecodeString(d.Auth)
		if err != nil {
			return err
		}
		mine, err := ecdh.P256().GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		salt := make([]byte, 16)
		_, _ = rand.Read(salt)
		msg, _ := json.Marshal(map[string]string{"text": clip(n.Text, 400), "link": n.Link, "id": n.ID})
		body, err := seal(msg, device, auth, mine, salt)
		if err != nil {
			return err
		}
		ticket, err := l.ticket(d.Endpoint)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(context.Background(), "POST", d.Endpoint, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", ticket)
		req.Header.Set("Content-Encoding", "aes128gcm")
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("TTL", "86400")
		res, err := pushClient.Do(req)
		if err != nil {
			return errors.New("the push service can't be reached")
		}
		defer res.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone { // turned off in the browser
			l.mu.Lock()
			l.forgetDevice(d.Endpoint)
			l.savePeople()
			l.mu.Unlock()
			return nil
		}
		if res.StatusCode >= 300 {
			return fmt.Errorf("the push service answered %d", res.StatusCode)
		}
		return nil
	}()
	if err != nil {
		log.Printf("A notification for %s wasn't sent: %v", name, err)
	}
}
