#!/bin/sh
# Starts the trial: LiveKit (calls) + Portal server. Open http://localhost:8080 afterwards.
cd "$(dirname "$0")"
mkdir -p data
[ -f data/livekit.secret ] || head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > data/livekit.secret
chmod 600 data/livekit.secret
LIVEKIT_KEYS="portal: $(cat data/livekit.secret)" bin/livekit-server --config livekit.yaml &
[ -f data/speechd.secret ] || head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > data/speechd.secret
chmod 600 data/speechd.secret
S=""; if [ -x ./speechd.sh ]; then PORTAL_SPEECHD_TOKEN="$(cat data/speechd.secret)" ./speechd.sh & S=http://127.0.0.1:8791; fi
T=""; [ -x ./transcriber.sh ] && T=./transcriber.sh
exec bin/portal serve -data data -web web -addr 127.0.0.1:8080 -transcriber "$T" -speech "$S"
