// Reelhouse is a household's own video site: upload a video, watch it being converted so that it plays everywhere, and
// keep, edit or delete it.
package main

import (
	"cmp"
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"
)

var version = "dev"

func env(name string, or int) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil && n >= 0 {
		return n
	}
	return or
}

func main() {
	log.SetFlags(log.LstdFlags)
	if len(os.Args) == 4 && os.Args[1] == "relay" {
		ln, err := net.Listen("tcp", os.Args[2])
		if err != nil {
			log.Fatal(err)
		}
		log.Printf("Passing %s on to %s", ln.Addr(), os.Args[3])
		log.Fatal(relay(ln, os.Args[3]))
	}
	if !findFilters() {
		log.Print("ffmpeg has no zscale filter: HDR videos will look paler")
	}
	// Two thirds of the processor at most: the server has other things to do.
	threads := env("REELHOUSE_THREADS", max(1, runtime.NumCPU()*2/3))
	lib, err := OpenLibrary(cmp.Or(os.Getenv("REELHOUSE_DATA"), "data"), threads, int64(env("REELHOUSE_KEEP_FREE_GB", 20))<<30)
	if err != nil {
		log.Fatal(err)
	}
	if lib.whisper, err = exec.LookPath("whisper-cli"); err != nil {
		log.Print("No whisper-cli: videos get no subtitles by themselves")
	}
	lib.autoSubs = os.Getenv("REELHOUSE_SUBTITLES") != "off"
	lib.ai = newTranslator(os.Getenv("REELHOUSE_AI_URL"), os.Getenv("REELHOUSE_AI_MODEL"))
	lib.helper = newHelper(os.Getenv("REELHOUSE_HELPER_URL"), os.Getenv("REELHOUSE_HELPER_KEY"))
	if addr := os.Getenv("REELHOUSE_OBS_ADDR"); addr != "" {
		if ln, err := net.Listen("tcp", addr); err != nil {
			log.Printf("OBS can't be taken in: %v", err)
		} else {
			lib.obsAddress = cmp.Or(os.Getenv("REELHOUSE_OBS_SHOWN"), "rtmp://"+ln.Addr().String()+"/live")
			go lib.ServeRTMP(ln)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	finished := make(chan struct{})
	go func() {
		var both sync.WaitGroup
		both.Go(func() { lib.Run(ctx) })
		both.Go(func() { lib.RunStreams(ctx) })
		both.Go(func() { lib.RunExtras(ctx) })
		both.Wait()
		close(finished)
	}()
	s := &Server{lib: lib, dev: os.Getenv("REELHOUSE_DEV_USER")}
	srv := &http.Server{Addr: cmp.Or(os.Getenv("REELHOUSE_ADDR"), ":8080"), Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		<-finished
		_ = srv.Close()
	}()
	log.Printf("Reelhouse %s on %s, converting with %d threads", version, srv.Addr, threads)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	<-finished
}
