# Reelhouse as a container, for Homeport. The program is built first, as reelhouse-ARCH (deploy.sh,
# or the image workflow). Everything it keeps is in /data.
# whisper.cpp writes the subtitles; its libggml-cpu picks the fastest code the processor has. (Alpine has them from 3.24.)
FROM alpine:3.24
RUN apk add --no-cache ffmpeg tzdata whisper.cpp libggml-cpu && whisper-cli --help >/dev/null
ARG TARGETARCH
COPY reelhouse-${TARGETARCH} /usr/local/bin/reelhouse
ENV REELHOUSE_DATA=/data
USER 1000:1000
EXPOSE 8080
VOLUME /data
CMD ["reelhouse"]
