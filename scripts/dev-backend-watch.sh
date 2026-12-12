#!/usr/bin/env bash
set -uo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$ROOT"

if ! command -v inotifywait >/dev/null 2>&1; then
	printf 'dev backend watcher requires inotifywait (install inotify-tools)\n' >&2
	exit 1
fi

for watch_path in cmd internal pkg web/discopanel/build/index.html web/discopanel/embed.go go.mod go.sum; do
	if [[ ! -e "$watch_path" ]]; then
		printf 'dev backend watcher cannot watch missing path: %s\n' "$watch_path" >&2
		exit 1
	fi
done

mkdir -p build
BIN="$ROOT/build/discopanel-dev"
TMP_BIN="$ROOT/build/.discopanel-dev.$$"
BACKEND_PID=
WATCH_PID=

stop_backend() {
	if [[ -n "${BACKEND_PID:-}" ]] && kill -0 "$BACKEND_PID" 2>/dev/null; then
		kill -TERM "$BACKEND_PID" 2>/dev/null || true
		wait "$BACKEND_PID" 2>/dev/null || true
	fi
	BACKEND_PID=
}

cleanup() {
	trap - INT TERM EXIT
	stop_backend
	if [[ -n "${WATCH_PID:-}" ]]; then
		kill "$WATCH_PID" 2>/dev/null || true
		wait "$WATCH_PID" 2>/dev/null || true
	fi
	rm -f "$TMP_BIN"
}
trap cleanup EXIT
trap 'exit 0' INT TERM

build_backend() {
	printf 'Building development backend...\n'
	if ! go build -o "$TMP_BIN" cmd/discopanel/main.go; then
		printf 'Backend build failed; keeping the current backend running.\n' >&2
		rm -f "$TMP_BIN"
		return 1
	fi
	mv -f "$TMP_BIN" "$BIN"
	return 0
}

embedded_index_signature() {
	local index=web/discopanel/build/index.html
	[[ -f "$index" ]] || return 0
	# Include inode/stat data so replacing the build directory is detected
	# even when index.html happens to retain the same content.
	printf '%s ' "$(stat -c '%i:%s:%y' "$index" 2>/dev/null)"
	cksum < "$index"
}

if ! build_backend; then
	printf 'Initial backend build failed; fix the error and restart make dev.\n' >&2
	exit 1
fi
"$BIN" &
BACKEND_PID=$!

# Watch Go inputs with inotify. Vite replaces its build directory atomically,
# which invalidates recursive watches, so poll the small index file instead of
# watching the generated build tree (or the much larger node_modules tree).
coproc WATCHER {
	inotifywait -m -r -e close_write,create,delete,move --format '%w%f' \
		cmd internal pkg web/discopanel/embed.go go.mod go.sum \
		2>/dev/null
}
WATCH_PID=$WATCHER_PID
last_index_signature=$(embedded_index_signature)
candidate_index_signature=
stable_index_checks=0

while true; do
	if ! kill -0 "$WATCH_PID" 2>/dev/null; then
		printf 'dev backend watcher: inotifywait exited unexpectedly\n' >&2
		exit 1
	fi
	should_build=false
	changed=
	if IFS= read -r -t 0.5 changed <&"${WATCHER[0]}"; then
		# Coalesce editor save bursts before deciding whether to rebuild.
		while IFS= read -r -t 0.35 next <&"${WATCHER[0]}"; do
			changed+=$'\n'"$next"
		done
		while IFS= read -r path; do
			case "$path" in
				cmd/*|internal/*|pkg/*|go.mod|go.sum|web/discopanel/embed.go)
					should_build=true
					break
					;;
			esac
		done <<< "$changed"
	fi

	# Require two consecutive equal observations before accepting an index
	# change, avoiding a rebuild against an in-progress Vite output.
	index_signature=$(embedded_index_signature)
	if [[ -z "$index_signature" ]]; then
		candidate_index_signature=
		stable_index_checks=0
	elif [[ "$index_signature" == "$last_index_signature" ]]; then
		candidate_index_signature=
		stable_index_checks=0
	elif [[ "$index_signature" == "$candidate_index_signature" ]]; then
		((stable_index_checks += 1))
		if ((stable_index_checks >= 2)); then
			should_build=true
			last_index_signature=$index_signature
			candidate_index_signature=
			stable_index_checks=0
		fi
	else
		candidate_index_signature=$index_signature
		stable_index_checks=1
	fi
	$should_build || continue
	if build_backend; then
		stop_backend
		"$BIN" &
		BACKEND_PID=$!
	fi
done
