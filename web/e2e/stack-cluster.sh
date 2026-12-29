#!/usr/bin/env bash
# Boots the two-instance linchange stack for the cluster end-to-end tests: one
# shared database, two server instances on different ports, and a cluster
# section that links them. Instance A plays the foreground role Playwright
# manages; instance B runs as a child and goes down with it.
#
# Mail listeners are off in both configs — the cluster tests exercise chat and
# calls, not mail — so the only ports in play are the two HTTP listeners and
# the WebRTC machinery the meetings need.
set -euo pipefail
cd "$(dirname "$0")/../.."

DB=${E2E_CLUSTER_DATABASE:-linchange_e2e_cluster}
ADDR=${E2E_USER:-e2e-user@example.com}
PASS=${E2E_PASSWORD:-'correct horse battery staple'}
PORT_A=${E2E_CLUSTER_PORT_A:-18090}
PORT_B=${E2E_CLUSTER_PORT_B:-18091}
SECRET=${E2E_CLUSTER_SECRET:-e2e-cluster-secret}

test -f .env || { echo "cluster-e2e: missing .env; run \`make dev-config\` first" >&2; exit 1; }
test -f linchange.dev.yaml || { echo "cluster-e2e: missing linchange.dev.yaml; run \`make dev-config\` first" >&2; exit 1; }
test -f web/dist/linchange-web/browser/en/index.html || { echo "cluster-e2e: missing web build; run \`cd web && npm run build\` first" >&2; exit 1; }

set -a; . ./.env; set +a

go build -o bin/linchange ./cmd/linchange
go run ./e2e/seed -config linchange.dev.yaml -database "$DB" -user "$ADDR" -password "$PASS"

# genConfig writes one instance's config: the shared database, every mail
# listener off, the HTTP listener and the public URLs on the instance's own
# port, and the cluster section naming the other member. TURN is switched off
# rather than remapped: two instances on one host cannot share its port or
# relay range, and the tests only ever reach loopback, where host candidates
# are enough.
genConfig() {
  local out=$1 node=$2 port=$3 other=$4 otherPort=$5
  sed -E \
    -e "s|^  url: .*|  url: postgres://linchange:linchange@127.0.0.1:55432/${DB}?sslmode=disable|" \
    -e "s|^  smtp_inbound: .*|  smtp_inbound: { addr: \"\" }|" \
    -e "s|^  smtp_submission: .*|  smtp_submission: { addr: \"\" }|" \
    -e "s|^  smtp_submission_tls: .*|  smtp_submission_tls: { addr: \"\" }|" \
    -e "s|^  imap: .*|  imap: { addr: \"\" }|" \
    -e "s|^  imaps: .*|  imaps: { addr: \"\" }|" \
    -e "s|^  pop3: .*|  pop3: { addr: \"\" }|" \
    -e "s|^  pop3s: .*|  pop3s: { addr: \"\" }|" \
    -e "s|^  http: .*|  http: { addr: \":${port}\" }|" \
    -e "s|^  public_url: .*|  public_url: http://127.0.0.1:${port}|" \
    linchange.dev.yaml > "$out"

  # Meeting invitations carry a join link built from meetings.public_url; it
  # has to name this instance, or an invitee following it lands on the other
  # one (or on a dead page). Written under the heading rather than appended,
  # because two public_url lines in one block are refused, not merged. The
  # per-organiser meeting ceiling is lifted with it: the shared e2e database
  # outlives a run and every run books meetings that stay non-expired.
  awk -v port="$port" '
    BEGIN { url = "  public_url: http://127.0.0.1:" port; limit = "  max_active_per_user: 500" }
    /^meetings:/ { print; print url; print limit; inmeetings = 1; seen = 1; next }
    inmeetings && /^  public_url:/ { next }
    inmeetings && /^  max_active_per_user:/ { next }
    inmeetings && /^[^ ]/ { inmeetings = 0 }
    { print }
    END { if (!seen) { print "meetings:"; print url; print limit } }
  ' "$out" > "$out.tmp" && mv "$out.tmp" "$out"

  awk '
    /^webrtc:/ { skip = 1; next }
    skip && /^[^ ]/ { skip = 0 }
    !skip { print }
  ' "$out" > "$out.tmp" && mv "$out.tmp" "$out"

  # TURN off, explicitly: the config defaults turn it on at :3478, and two
  # instances on one host cannot share the port (or the relay range). The
  # tests only ever reach loopback, where host candidates are enough.
  cat >> "$out" <<YAML

webrtc:
  turn:
    enabled: false
YAML

  cat >> "$out" <<YAML

cluster:
  node: ${node}
  secret: ${SECRET}
  members:
    - id: ${other}
      url: http://127.0.0.1:${otherPort}
YAML
}

genConfig .e2e-cluster-a.yaml a "$PORT_A" b "$PORT_B"
genConfig .e2e-cluster-b.yaml b "$PORT_B" a "$PORT_A"

WEB_DIR=web/dist/linchange-web/browser
./bin/linchange --config .e2e-cluster-b.yaml --web-dir "$WEB_DIR" >/tmp/opencode/e2e-cluster-b.log 2>&1 &
B_PID=$!
./bin/linchange --config .e2e-cluster-a.yaml --web-dir "$WEB_DIR" >/tmp/opencode/e2e-cluster-a.log 2>&1 &
A_PID=$!

cleanup() { kill "$A_PID" "$B_PID" 2>/dev/null || true; }
trap cleanup EXIT TERM INT

# Both instances have to be serving before the tests start: Playwright only
# watches A's healthz, and a test that opens on B before B is up would race
# the bind. The wait is bounded — a server that never comes up fails here
# rather than hanging the suite.
for port in "$PORT_A" "$PORT_B"; do
  up=0
  for _ in $(seq 1 240); do
    if curl -fsS "http://127.0.0.1:${port}/healthz" >/dev/null 2>&1; then
      up=1
      break
    fi
    sleep 0.5
  done
  if [ "$up" != 1 ]; then
    echo "cluster-e2e: the instance on :${port} never became healthy" >&2
    exit 1
  fi
done

wait "$A_PID"
