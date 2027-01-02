# Reelhouse

A household's own video site, for [Homeport](https://github.com/moreno001-create/homeport): upload any video, watch it being converted so it plays on
every device, and edit or delete it.

- Uploads go in pieces, with speed and time left; they can be paused, and go on after a lost connection or a closed page.
- Each video's codecs are shown, with what they're turned into and why. H.264 with AAC or MP3 sound is kept as it is.
- Conversions run one at a time with live progress, and start again after a restart.
- Playing adapts to the connection (HLS): after a video is ready, 1080p, 720p and 480p versions are made in the background,
  next to a copy at its own quality. The viewer can also choose one.
- People edit and delete their own videos, admins everyone's. Deleted videos stay in the trash for 14 days.
- Share makes a link that opens a video or a whole album without an account, with an end date and a password if wanted, and
  counts how often it's played.
- Continue watching (on every device), albums, playing the next video by itself, comments and hearts.
- Subtitles are written on the server with [whisper.cpp](https://github.com/ggml-org/whisper.cpp), or come from an .srt or .vtt file; searching finds
  what was said. The model (190 MB) is downloaded once, into the data folder. `REELHOUSE_SUBTITLES=off` leaves them out.
- Subtitles in other languages: English is made by the speech model, the others by a local AI (`REELHOUSE_AI_URL`, anything that speaks OpenAI's
  API such as LM Studio or Ollama; `REELHOUSE_AI_MODEL` if it shouldn't be the first one listed). Nothing is sent elsewhere.
- Series: names like "The Show S01E04" are recognized, and episodes are grouped by season and played in order. The opening that a season's episodes
  share is found by its sound, and can be skipped.
- A hidden section with a password of its own: until it's opened, its videos are in no list, search, album, news, storage page or link, for anyone,
  admins included. It locks after 30 minutes without use. Its files aren't encrypted on the drive.
- Trimming, with the whole video kept until it's deleted; pictures along the timeline; keyboard shortcuts (press ?); stats for nerds (right-click the video, or press I): codecs, quality, dropped frames, connection and buffer.
- A video can be for chosen people only. Several videos can be chosen at once, for an album, who can watch, or the trash.
- What's said can be read next to the video and searched in; chapters mark moments on the timeline.
- Highlights: parts of several videos joined into a new one.
- Going live from a browser with a camera or the screen, with or without a recording, which becomes an ordinary video. Others see it about ten
  seconds later. It needs https. A stream ends when nothing came in for 90 seconds; at most three are on at once.
- The original quality of HEVC and AV1 videos, HDR included, next to the converted one: devices with a chip for it get that by themselves when the
  connection is fast enough, and the others get H.264. Chosen when adding a video.
- Going live with OBS, up to 4K: `REELHOUSE_OBS_ADDR=:1935` opens a port for it (RTMP), and `REELHOUSE_OBS_SHOWN` is the address people see, such as
  `rtmp://SERVER:1935/live`. Each person makes a key on the Go live page. The picture is passed on as it is; above 1080p, and for
  HEVC and AV1, H.264 in 1080p is made next to it. RTMP isn't
  encrypted: keep the port on the home network.
- Watching together: the video plays at the same moment for everyone in it, with a small chat.
- The video plays on in a corner while browsing (each device can turn that off), or in a floating window (P); "Play on a TV" uses the browser's own AirPlay or Chromecast. The TV
  gets an address that works for 12 hours, as it can't sign in.
- Smaller copies for slow connections are optional: an admin chooses for the site (Storage), whoever adds a video for that one.
- The Conversions page shows the line: stop or start all at once, do one first, or keep the heavy work for the night.
- The Duplicates page finds videos that are here twice, also the same film in another format or size (by its timeline pictures), and lets you choose which to keep.
- An app for Android TV and Google TV (in `tv/`), for the remote: rows of videos and albums, going on where the TV was, search, subtitles, quality and
  the next video by itself. A TV is let in with a code it shows, typed in under "Connect a TV", and sent away there. It gets the videos everyone may
  watch. To build it: put `reelhouse.address=https://…` in `tv/local.properties` (or type the address on the TV), run `./gradlew assembleRelease` in
  `tv/`, and put `app/build/outputs/apk/release/app-release.apk` on the TV with `adb install`.
- Statistics for admins: time watched per day or week, the most watched videos, and the ones nobody has watched with the room they take. Without
  names, and the hidden section's only while it's open.
- When a video doesn't play, the player says what it knows and offers another way; admins see what it tried on the Storage page.
- Downloads in a smaller size, skipping files that are there already (exactly the same file, whatever its name), a row with this day in earlier years, and a storage page.
- News of new videos, comments and finished conversions, also as notifications when the page is closed (Web Push, encrypted; they go through the
  browser's maker). It can be put on the home screen; on Android videos can then be sent to it from the share menu. These need https.
- Admins can add many videos at once from the `import` folder in the data folder, each folder as an album.
- When the app is public in Homeport, anyone can watch, except videos marked for people with an account. Everything else
  needs signing in.

On a Mac, Homeport can convert on the video chip, which containers can't reach (`REELHOUSE_HELPER_URL` and `REELHOUSE_HELPER_KEY`, set by the catalog).
Without it, or when it can't do a video, the processor does it.

Go, plain JavaScript, ffmpeg and whisper.cpp; no database (each video's folder has a `video.json`; `albums.json`, `people.json` and `settings.json` are next to them). `web/hls/hls.js` is
[hls.js](https://github.com/video-dev/hls.js) 1.7.5 (light build, Apache 2.0), for browsers other than Apple's.

    REELHOUSE_DEV_USER=me:admins go run .   # try it on http://localhost:8080 (needs ffmpeg)
    go test -race .
    ./deploy.sh                             # build and install it on the Homeport server

It trusts the `Remote-User`, `Remote-Groups` and `Remote-Access` headers, so only Homeport may reach its port. Share links
and the public mode need a Homeport that knows `guests` in the manifest.
