# Reelhouse

A household's own video site, for [Homeport](https://github.com/moreno001-create/homeport): upload any video, watch it being converted so it plays on
every device, and edit or delete it.

- Uploads go in pieces, with speed and time left; they can be paused, and go on after a lost connection or a closed page.
- Each video's codecs are shown, with what they're turned into and why. H.264 with AAC or MP3 sound is kept as it is.
- Conversions run one at a time with live progress, and start again after a restart.
- Playing adapts to the connection (HLS): after a video is ready, 1080p, 720p and 480p versions are made in the background,
  next to a copy at its own quality. The viewer can also choose one.
- People edit and delete their own videos, admins everyone's. Deleted videos stay in the trash for 14 days.
- Share makes a link that opens one video without an account, until it's turned off.
- When the app is public in Homeport, anyone can watch, except videos marked for people with an account. Everything else
  needs signing in.

Go, plain JavaScript and ffmpeg; no database (each video's folder has a `video.json`). `web/hls/hls.js` is
[hls.js](https://github.com/video-dev/hls.js) 1.7.5 (light build, Apache 2.0), for browsers other than Apple's.

    REELHOUSE_DEV_USER=me:admins go run .   # try it on http://localhost:8080 (needs ffmpeg)
    go test -race .
    ./deploy.sh                             # build and install it on the Homeport server

It trusts the `Remote-User`, `Remote-Groups` and `Remote-Access` headers, so only Homeport may reach its port. Share links
and the public mode need a Homeport that knows `guests` in the manifest.
