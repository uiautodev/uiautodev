#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BACKEND_PORT="${DEV_BACKEND_PORT:-33299}"
FRONTEND_PORT="${DEV_FRONTEND_PORT:-5173}"
BACKEND_URL="http://127.0.0.1:${BACKEND_PORT}"
DEV_BIN="${ROOT}/dist/uiautodev-server-dev"
BACKEND_LOG="${TMPDIR:-/tmp}/uiautodev-dev-backend.log"
BACKEND_PID=""
WATCH_PID=""
# One registry file per dev.sh run: concurrent starts cannot clobber each
# other's registration, and each run removes only its own file.
WATCH_REGISTRY="${TMPDIR:-/tmp}/uiautodev-dev-watch.$(printf '%s' "${ROOT}" | cksum | awk '{print $1}').d"
WATCH_REGISTRY_FILE="${WATCH_REGISTRY}/$$.pid"
BUILD_TMP=""

cleanup() {
	stop_watcher
	stop_backend
	[[ -n "${BUILD_TMP}" ]] && rm -f "${BUILD_TMP}"
	rm -f "${WATCH_REGISTRY_FILE}"
	rmdir "${WATCH_REGISTRY}" 2>/dev/null || true
}
# Signal traps must exit: a trap that only cleans up would let bash continue
# the script after the signal. Exiting runs the EXIT trap, which cleans up.
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'exit 129' HUP

stop_backend() {
	if [[ -n "${BACKEND_PID}" ]] && kill -0 "${BACKEND_PID}" 2>/dev/null; then
		kill "${BACKEND_PID}" 2>/dev/null || true
		wait "${BACKEND_PID}" 2>/dev/null || true
	fi
	BACKEND_PID=""
}

# Stop the file watcher and bound the wait: the watcher may be in the middle
# of a build, and a wedged watcher must not keep the terminal trapped.
stop_watcher() {
	[[ -n "${WATCH_PID}" ]] || return 0
	if kill -0 "${WATCH_PID}" 2>/dev/null; then
		kill "${WATCH_PID}" 2>/dev/null || true
		for _ in $(seq 1 50); do
			kill -0 "${WATCH_PID}" 2>/dev/null || break
			sleep 0.1
		done
		kill -9 "${WATCH_PID}" 2>/dev/null || true
	fi
	wait "${WATCH_PID}" 2>/dev/null || true
}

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

backend_hash() {
	case "$(uname -s)" in
	Darwin | FreeBSD)
		{
			find "${ROOT}/cmd" "${ROOT}/webserver" "${ROOT}/version" -type f -name '*.go' -exec stat -f '%m %z %N' {} +
			stat -f '%m %z %N' "${ROOT}/go.mod" "${ROOT}/go.sum"
		} | sort | cksum
		;;
	*)
		{
			find "${ROOT}/cmd" "${ROOT}/webserver" "${ROOT}/version" -type f -name '*.go' -exec stat -c '%Y %s %n' {} +
			stat -c '%Y %s %n' "${ROOT}/go.mod" "${ROOT}/go.sum"
		} | sort | cksum
		;;
	esac
}

stop_watcher_pid() {
	local pid="$1"
	[[ -n "${pid}" ]] || return 0
	kill -0 "${pid}" 2>/dev/null || return 0
	# A recycled PID must not be killed: only stop this script's watcher.
	case "$(ps -o command= -p "${pid}" 2>/dev/null || true)" in
	*bash*dev.sh*) ;;
	*) return 0 ;;
	esac
	echo "Stopping a stale dev watcher (pid: ${pid})..."
	kill "${pid}" 2>/dev/null || true
	for _ in $(seq 1 50); do
		kill -0 "${pid}" 2>/dev/null || break
		sleep 0.1
	done
	kill -9 "${pid}" 2>/dev/null || true
}

# A previous run can leave its file watcher behind when the terminal is closed
# hard or the script is killed with SIGKILL. The stale watcher would rebuild
# the backend into the same output path while this run is starting, so stop it
# first. The registry is scoped to this checkout and holds one file per run.
stop_stale_watcher() {
	local file pid
	for file in "${WATCH_REGISTRY}"/*.pid; do
		[[ -e "${file}" ]] || continue
		pid="$(cat "${file}" 2>/dev/null || true)"
		rm -f "${file}"
		stop_watcher_pid "${pid}"
	done
	rmdir "${WATCH_REGISTRY}" 2>/dev/null || true
}

build_backend() {
	# Build to a private temporary file: a stale watcher from another run must
	# never be able to delete this build's output before it is renamed.
	local tmp
	tmp="$(mktemp "${DEV_BIN}.XXXXXX")"
	BUILD_TMP="${tmp}"
	if ! go build -trimpath -o "${tmp}" ./cmd/uiautodev-server; then
		rm -f "${tmp}"
		BUILD_TMP=""
		return 1
	fi
	mv -f "${tmp}" "${DEV_BIN}"
	BUILD_TMP=""
}

start_backend() {
	"${DEV_BIN}" -addr "127.0.0.1:${BACKEND_PORT}" -proxy-log "${ROOT}/proxy.log" -verbose >>"${BACKEND_LOG}" 2>&1 &
	BACKEND_PID=$!
	for _ in $(seq 1 50); do
		if curl -fsS "${BACKEND_URL}/healthz" >/dev/null 2>&1 && kill -0 "${BACKEND_PID}" 2>/dev/null; then
			return 0
		fi
		if ! kill -0 "${BACKEND_PID}" 2>/dev/null; then
			echo "Backend failed to start; see ${BACKEND_LOG}" >&2
			return 1
		fi
		sleep 0.15
	done
	echo "Backend did not become healthy; see ${BACKEND_LOG}" >&2
	return 1
}

watch_backend() {
	local last current
	# The main shell cannot see the PID of a backend the watcher restarted, so
	# the watcher stops its own backend and removes its private build output.
	# Signal traps must exit so the watcher does not keep looping after a TERM.
	trap 'rm -f "${BUILD_TMP}"; stop_backend' EXIT
	trap 'exit 0' TERM HUP
	last="$(backend_hash)"
	while true; do
		sleep 1
		current="$(backend_hash)"
		[[ "${current}" == "${last}" ]] && continue
		last="${current}"
		echo "[dev] backend changed, rebuilding..."
		if ! build_backend; then
			echo "[dev] backend build failed; keeping the running process" >&2
			continue
		fi
		stop_backend
		if ! start_backend; then
			return 1
		fi
		echo "[dev] backend restarted"
	done
}

# Free both dev ports. Frontend first: killing a previous dev.sh instance lets
# its own trap stop the backend and file watcher before we start ours.
stop_stale_watcher
stop_port_occupant "${FRONTEND_PORT}"
stop_port_occupant "${BACKEND_PORT}"

cd "${ROOT}/frontend"
if [[ ! -d node_modules ]]; then
	echo "Installing frontend dependencies..."
	bun install
fi

# The backend embeds a snapshot of the SPA (go:embed), so http://<backend>/…
# works without vite and session links can be shared. Rebuild that snapshot only
# when it is missing or the frontend sources changed since the last build; vite
# still serves the hot-reload copy on FRONTEND_PORT.
sync_embedded_frontend() {
	local build_dir="${ROOT}/frontend/build"
	local embed_dir="${ROOT}/cmd/uiautodev-server/frontend_build"
	local stale=""
	if [[ -f "${build_dir}/index.html" ]]; then
		stale="$(find "${ROOT}/frontend/src" "${ROOT}/frontend/static" "${ROOT}/frontend/package.json" \
			-newer "${build_dir}/index.html" -print -quit 2>/dev/null || true)"
	fi
	if [[ ! -f "${build_dir}/index.html" || -n "${stale}" ]]; then
		echo "Building frontend for the embedded server..."
		if ! ( cd "${ROOT}/frontend" && bun run build ); then
			echo "Frontend build failed; http://<backend> keeps its previous snapshot (vite still works)." >&2
			return 0
		fi
	fi
	rm -rf "${embed_dir}"
	if [[ -d "${build_dir}" ]]; then
		cp -r "${build_dir}" "${embed_dir}"
	else
		mkdir -p "${embed_dir}"
		echo hello >"${embed_dir}/hello.txt"
	fi
}

cd "${ROOT}"
sync_embedded_frontend
mkdir -p dist
# A SIGKILL during a build can leave a private temporary binary behind. Only
# purge old ones: a concurrent run may still be writing its own fresh file.
find "${ROOT}/dist" -maxdepth 1 -name 'uiautodev-server-dev.??????' -mmin +120 -delete 2>/dev/null || true
echo "Building backend..."
build_backend

echo ""
echo "uiautodev dev"
echo "  Backend:  ${BACKEND_URL}  (watching Go files)"
echo "  Frontend: http://localhost:${FRONTEND_PORT}"
echo "  Log:      ${BACKEND_LOG}"
echo ""

start_backend
mkdir -p "${WATCH_REGISTRY}"
watch_backend &
WATCH_PID=$!
printf '%s\n' "${WATCH_PID}" >"${WATCH_REGISTRY_FILE}"

cd "${ROOT}/frontend"
# No exec: the shell must outlive the dev server so the EXIT trap stops the
# watcher and backend when the server exits or the terminal closes.
bun run dev --port "${FRONTEND_PORT}" --strictPort
