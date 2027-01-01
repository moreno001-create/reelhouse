package main

import (
	"io"
	"log"
	"net"
	"time"
)

// relay passes what comes in on one port on to another. It runs in a container of its own that holds OBS's port on the
// home network: when that can't be opened (another app has it, or the server's address changed), only OBS is without.
func relay(ln net.Listener, to string) error {
	slots := make(chan struct{}, maxCalls)
	for {
		slots <- struct{}{}
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer func() { <-slots }()
			defer c.Close()
			d, err := net.DialTimeout("tcp", to, 5*time.Second)
			if err != nil {
				log.Print(err)
				return
			}
			defer d.Close()
			go func() { _, _ = io.Copy(c, d); c.Close() }()
			_, _ = io.Copy(d, c)
		}()
	}
}
