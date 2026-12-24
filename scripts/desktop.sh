#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
VITE_PORT="${DESKTOP_VITE_PORT:-9245}"
# The embedded API port is fixed at localhost:44944 in desktop/app.go; API_PORT
# is only used to stop a leftover desktop app before starting Wails dev.
API_PORT=44944

port_pids() {
	local port="$1"
	lsof -ti "tcp:${port}" -sTCP:LISTEN 2>/dev/null || true
}

# Free a port: stop whatever is already listening on it.
stop_port_occupant() {
	local port="$1" pids pids_display
	pids="$(port_pids "${port}" | tr '\n' ' ')"
	pids="${pids% }"
	[[ -z "${pids}" ]] && return 0

	pids_display="${pids// /, }"
	echo "Port ${port} is in use (pid: ${pids_display}); stopping it..."
	# shellcheck disable=SC2086
	kill ${pids} 2>/dev/null || true
	for _ in $(seq 1 30); do
		[[ -z "$(port_pids "${port}")" ]] && return 0
		sleep 0.1
	done

	echo "Port ${port} still in use; forcing stop." >&2
	# shellcheck disable=SC2086
	kill -9 ${pids} 2>/dev/null || true
	for _ in $(seq 1 20); do
		[[ -z "$(port_pids "${port}")" ]] && return 0
		sleep 0.1
	done

	echo "Failed to free port ${port}." >&2
	return 1
}

# Free the Vite dev port and the desktop app's embedded API port. Otherwise a
# previously running desktop app would keep serving the embedded API.
stop_port_occupant "${VITE_PORT}"
stop_port_occupant "${API_PORT}"

cd "${ROOT}"
export EXTRA_TAGS="${EXTRA_TAGS:-devtools,private_mac_apis}"
exec wails3 dev -config ./build/config.yml -port "${VITE_PORT}"
