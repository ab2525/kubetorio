# shellcheck shell=bash
# Serialize native Factorio spike runs across parallel agent sessions.
#
# macOS allows only one native Factorio instance at a time, so every spike
# that executes the Steam/client binary must hold this lock from before its
# first invocation until its last Factorio process has exited. Without it,
# one session's cleanup kills another session's server or client.
#
# The lock is an advisory kernel file lock (lockf on macOS, flock on Linux),
# not the existence of a file: if the holder dies, the kernel releases the
# lock. There is no stale-lock cleanup and no start-time pgrep race.
#
# Usage:
#   source "$ROOT/test/spikes/lib/factorio-native-lock.sh"
#   factorio_native_lock_acquire
#   factorio_native_require_idle "S2"
#   ...
#   factorio_native_lock_release   # optional; shell exit also releases
#
# KUBETORIO_FACTORIO_LOCK overrides the lock file. The default is per-user in
# /tmp so all worktrees and sessions of one user share it. A positive
# KUBETORIO_FACTORIO_LOCK_TIMEOUT bounds the wait in seconds; 0 waits forever.

_FACTORIO_NATIVE_LOCK_FD=9
_FACTORIO_NATIVE_LOCK_HELD=0

factorio_native_lock_acquire() {
  if [[ "$_FACTORIO_NATIVE_LOCK_HELD" == 1 ]]; then
    return 0
  fi

  local lock_file="${KUBETORIO_FACTORIO_LOCK:-/tmp/kubetorio-factorio-native-$(id -u).lock}"
  local timeout="${KUBETORIO_FACTORIO_LOCK_TIMEOUT:-0}"

  # Keep one open file description for the shell's lifetime. lockf/flock
  # attach the lock to this descriptor, so the lock survives until this
  # shell and every child that inherited fd 9 have exited. The file itself
  # is harmless and may remain after the run.
  exec 9>"$lock_file"

  if command -v lockf >/dev/null 2>&1; then
    if ! lockf -s -t 0 "$_FACTORIO_NATIVE_LOCK_FD" 2>/dev/null; then
      echo "Waiting for the native Factorio lock: $lock_file" >&2
      if [[ "$timeout" =~ ^[0-9]+$ ]] && (( timeout > 0 )); then
        if ! lockf -s -t "$timeout" "$_FACTORIO_NATIVE_LOCK_FD"; then
          echo "Timed out waiting for the native Factorio lock." >&2
          return 1
        fi
      else
        lockf -s "$_FACTORIO_NATIVE_LOCK_FD"
      fi
    fi
  elif command -v flock >/dev/null 2>&1; then
    if ! flock -n "$_FACTORIO_NATIVE_LOCK_FD"; then
      echo "Waiting for the native Factorio lock: $lock_file" >&2
      if [[ "$timeout" =~ ^[0-9]+$ ]] && (( timeout > 0 )); then
        if ! flock -w "$timeout" "$_FACTORIO_NATIVE_LOCK_FD"; then
          echo "Timed out waiting for the native Factorio lock." >&2
          return 1
        fi
      else
        flock "$_FACTORIO_NATIVE_LOCK_FD"
      fi
    fi
  else
    echo "No file-lock utility (lockf or flock); refusing to run native Factorio spikes." >&2
    return 1
  fi

  _FACTORIO_NATIVE_LOCK_HELD=1
}

factorio_native_lock_release() {
  if [[ "$_FACTORIO_NATIVE_LOCK_HELD" == 1 ]]; then
    exec 9>&-
    _FACTORIO_NATIVE_LOCK_HELD=0
  fi
}

# Fail if a native Factorio process exists outside this lock (for example a
# manually opened client or an old script that does not use the lock). The
# start-time pgrep check alone used to race; now cooperating spikes wait.
factorio_native_require_idle() {
  local name="${1:-this spike}"
  if ! command -v pgrep >/dev/null 2>&1; then
    echo "pgrep is required to check for a running native Factorio." >&2
    return 1
  fi
  if pgrep -x factorio >/dev/null 2>&1; then
    echo "A Factorio process is running outside the native spike lock; stop it before running $name." >&2
    pgrep -fl factorio >&2 || true
    return 1
  fi
}

# Stop a process started with job control (set -m), whose pid is therefore
# also its process-group id. Signalling the group catches Steam trampoline
# children without touching processes owned by another session.
factorio_native_stop_group() {
  local pid="${1:-}"
  if [[ -z "$pid" ]]; then
    return 0
  fi
  kill -TERM -- "-$pid" >/dev/null 2>&1 || kill -TERM "$pid" >/dev/null 2>&1 || true
  wait "$pid" 2>/dev/null || true
}
