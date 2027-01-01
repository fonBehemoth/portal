#!/bin/sh
# Starts the trial: LiveKit (calls) + Portal server. Open http://localhost:8080 afterwards.
cd "$(dirname "$0")"
mkdir -p data
[ -f data/livekit.secret ] || head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > data/livekit.secret
chmod 600 data/livekit.secret
LIVEKIT_KEYS="portal: $(cat data/livekit.secret)" bin/livekit-server --config livekit.yaml &
T=""; [ -x ./transcriber.sh ] && T=./transcriber.sh
exec bin/portal serve -data data -web web -addr 127.0.0.1:8080 -transcriber "$T"
