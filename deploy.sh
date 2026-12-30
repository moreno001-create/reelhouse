#!/usr/bin/env bash
# deploy.sh          test Reelhouse, build it on the Homeport server, and install it there (or restart it with the new version)
# deploy.sh build    only build it there
# Videos are in the app's data folder and are never touched.
set -euo pipefail
cd "$(dirname "$0")"
# Where: a file "deploy.env" (not in git) with REELHOUSE_HOST=the server and REELHOUSE_DOMAIN=its address in Homeport.
if [ -f deploy.env ]; then . ./deploy.env; fi
HOST="${REELHOUSE_HOST:?say which server, in deploy.env}"; DOMAIN="${REELHOUSE_DOMAIN:?say which address, in deploy.env}"
IMAGE="$(sed -n 's/^ *image: \(reelhouse-local:.*\)/\1/p' homeport.yaml | head -1)"
VERSION="$(git describe --always --dirty 2>/dev/null || date +%Y%m%d)"
go vet . && go test .
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o reelhouse-arm64 .
# The base image is public, so it's fetched with an empty Docker login: the server's keychain is locked over SSH.
COPYFILE_DISABLE=1 tar --format ustar --no-xattrs -cf - Dockerfile reelhouse-arm64 | ssh "$HOST" "
  export PATH=\$PATH:/usr/local/bin DOCKER_HOST=unix://\$HOME/.orbstack/run/docker.sock DOCKER_CONFIG=\$(mktemp -d)
  trap 'rm -rf \"\$DOCKER_CONFIG\"' EXIT; echo '{\"auths\":{\"none.invalid\":{}}}' >\"\$DOCKER_CONFIG/config.json\"; ln -s ~/.docker/cli-plugins \"\$DOCKER_CONFIG/cli-plugins\"
  docker build -q -t $IMAGE -"
[ "${1:-}" = build ] && exit
ASK='curl -sS --fail-with-body --unix-socket "$HOME/Library/Application Support/Homeport/homeport.sock"'
if ssh "$HOST" "$ASK http://homeport/api/apps" | python3 -c 'import json,sys; sys.exit(not any(a["id"] == "reelhouse" for a in json.load(sys.stdin)))'; then
  # Homeport reads the app's setup from its own copy of homeport.yaml.
  ssh "$HOST" 'cd "$HOME/Library/Application Support/Homeport/apps/reelhouse" && cat >homeport.yaml.new && mv homeport.yaml.new homeport.yaml' <homeport.yaml
  ssh "$HOST" "PATH=\$PATH:/usr/local/bin:/opt/homebrew/bin homeport app update reelhouse"
  exit
fi
# The first time: for everyone with a Homeport account. Who can open it is changed in Homeport's admin page.
JOB=$(DOMAIN="$DOMAIN" VERSION="$VERSION" python3 -c '
import json, os
print(json.dumps({"manifest": open("homeport.yaml").read(), "domain": os.environ["DOMAIN"], "access": {"groups": ["all"]},
  "source": {"url": "local:Developer/Reelhouse", "commit": os.environ["VERSION"], "by": "admin"}}))' |
  ssh "$HOST" "$ASK -H 'Content-Type: application/json' --data-binary @- http://homeport/api/apps" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
for _ in $(seq 120); do
  STATE=$(ssh "$HOST" "$ASK http://homeport/api/jobs/$JOB")
  if python3 -c 'import json,sys; sys.exit(json.loads(sys.argv[1]).get("status") == "running")' "$STATE"; then break; fi
  sleep 2
done
python3 -c 'import json,sys; j = json.loads(sys.argv[1]); print(j.get("log", "")[-1500:]); print(j.get("status"), j.get("error") or "")' "$STATE"
echo "https://$DOMAIN"
