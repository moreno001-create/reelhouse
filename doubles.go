package main

import (
	"image"
	"image/jpeg"
	"math/bits"
	"net/http"
	"os"
	"slices"
	"sync"
)

// Doubles are videos that are here more than once: made from the same file, or the same film in another format or size.
// The second kind is found with the small pictures along the timeline, which are there already. Nothing is ever deleted
// by itself: this only shows them.

// look is a video's pictures, each as 64 bits: where it gets darker from left to right. 0 stands for an even picture,
// which says nothing.
type look struct {
	made string
	bits []uint64
}

type looks struct {
	mu   sync.Mutex
	of   map[string]look
	busy sync.Mutex // one person's question at a time
}

const (
	cellsX, cellsY = 9, 8
	even           = 5  // pictures with less difference than this between light and dark say nothing
	near           = 10 // of the 64 bits that may differ
)

// lookAt reads the pictures of preview.jpg.
func lookAt(path string, p *Preview) []uint64 {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	img, err := jpeg.Decode(f)
	if err != nil {
		return nil
	}
	pic, ok := img.(*image.YCbCr)
	if !ok || pic.Rect.Dx() < 10*p.Width || pic.Rect.Dy() < (p.Count+9)/10*p.Height || p.Width < cellsX || p.Height < cellsY {
		return nil
	}
	out := make([]uint64, p.Count)
	for i := range out {
		left, top := i%10*p.Width, i/10*p.Height
		var cells [cellsX * cellsY]int
		least, most := 255, 0
		for c := range cells {
			x0, x1 := left+c%cellsX*p.Width/cellsX, left+(c%cellsX+1)*p.Width/cellsX
			y0, y1 := top+c/cellsX*p.Height/cellsY, top+(c/cellsX+1)*p.Height/cellsY
			sum := 0
			for y := y0; y < y1; y++ {
				for _, b := range pic.Y[y*pic.YStride+x0 : y*pic.YStride+x1] {
					sum += int(b)
				}
			}
			cells[c] = sum / ((x1 - x0) * (y1 - y0))
			least, most = min(least, cells[c]), max(most, cells[c])
		}
		if most-least < even*2 {
			continue
		}
		for y := range cellsY {
			for x := range cellsX - 1 {
				out[i] <<= 1
				if cells[y*cellsX+x] > cells[y*cellsX+x+1] {
					out[i] |= 1
				}
			}
		}
	}
	return out
}

// alike says whether two videos show the same, moment by moment.
func alike(a, b []uint64) bool {
	var far []int
	for i := range min(len(a), len(b)) {
		if a[i] != 0 && b[i] != 0 {
			far = append(far, bits.OnesCount64(a[i]^b[i]))
		}
	}
	if len(far) < 4 || len(far)*2 < min(len(a), len(b)) {
		return false // too short or too even to tell
	}
	slices.Sort(far)
	// Around a cut two copies may show different moments, so some may be far off.
	return far[len(far)/2] <= near && far[len(far)*7/10] <= near*2
}

type doubleGroup struct {
	Videos []string `json:"videos"`
	Same   bool     `json:"same"` // all made from the same file
}

func sameFile(a, b *Video) bool {
	if a.Print != "" && b.Print != "" {
		return a.Print == b.Print
	}
	return a.Source != nil && b.Source != nil && a.Source.Size == b.Source.Size && a.File == b.File
}

// doubles finds them among the videos someone may see; the ones in the hidden section are only told of there.
func (s *Server) doubles(w http.ResponseWriter, r *http.Request, p Person) error {
	hidden := r.URL.Query().Get("hidden") == "1"
	if hidden && !p.Open {
		return errLocked
	}
	l := s.lib
	l.looks.busy.Lock()
	defer l.looks.busy.Unlock()
	var list []Video
	later := 0
	for _, v := range l.List() {
		if v.Deleted == nil && (v.Status == Ready || v.Status == Failed) && v.seenBy(p) && (hidden || !v.Hidden) {
			list = append(list, v)
		}
	}
	slices.SortFunc(list, func(a, b Video) int { return a.Added.Compare(b.Added) })
	pics := make([][]uint64, len(list))
	var wait sync.WaitGroup
	slots := make(chan struct{}, 3)
	for i := range list {
		v := &list[i]
		if v.Result == nil || v.Preview == nil || v.Preview.Of != v.Made {
			if v.Result != nil {
				later++
			}
			continue
		}
		l.looks.mu.Lock()
		got, ok := l.looks.of[v.ID]
		l.looks.mu.Unlock()
		if ok && got.made == v.Made {
			pics[i] = got.bits
			continue
		}
		slots <- struct{}{}
		wait.Go(func() {
			defer func() { <-slots }()
			if v.Preview.Count > 0 {
				pics[i] = lookAt(l.path(v.ID, "preview.jpg"), v.Preview)
			}
			l.looks.mu.Lock()
			l.looks.of[v.ID] = look{v.Made, pics[i]}
			l.looks.mu.Unlock()
		})
	}
	wait.Wait()

	in := make([]int, len(list)) // the first of the group each is in
	for i := range list {
		in[i] = i
	}
	for i := range list {
		for k := i + 1; k < len(list); k++ {
			a, b := &list[i], &list[k]
			same := sameFile(a, b)
			if !same && a.Result != nil && b.Result != nil {
				d := a.Result.Duration - b.Result.Duration
				same = max(d, -d) <= max(1, a.Result.Duration/200) && alike(pics[i], pics[k])
			}
			if from, to := in[k], in[i]; same && from != to {
				for x := range in {
					if in[x] == from {
						in[x] = to
					}
				}
			}
		}
	}
	groups := []doubleGroup{}
	for first := range list {
		g := doubleGroup{Same: true}
		wanted, own := !hidden, false
		for i := range list {
			if in[i] == first {
				g.Videos = append(g.Videos, list[i].ID)
				g.Same = g.Same && sameFile(&list[first], &list[i])
				wanted = wanted || list[i].Hidden
				own = own || list[i].manages(p)
			}
		}
		if len(g.Videos) > 1 && wanted && own {
			groups = append(groups, g)
		}
	}
	reply(w, http.StatusOK, map[string]any{"groups": groups, "later": later})
	return nil
}
