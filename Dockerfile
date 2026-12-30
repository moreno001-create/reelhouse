# Reelhouse as a container, for Homeport. The program is built first, as reelhouse-ARCH (deploy.sh,
# or the image workflow). Everything it keeps is in /data.
FROM alpine:3.22
RUN apk add --no-cache ffmpeg tzdata
ARG TARGETARCH
COPY reelhouse-${TARGETARCH} /usr/local/bin/reelhouse
ENV REELHOUSE_DATA=/data
USER 1000:1000
EXPOSE 8080
VOLUME /data
CMD ["reelhouse"]
