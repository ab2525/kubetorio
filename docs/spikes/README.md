# M0 spikes

One short write-up per M0 spike (S1–S10, spec §12) lands here. The skeleton
ticket KUB-22 does not run the spikes; they are separate work.

## Native Factorio runs are serialized

The native macOS spikes (S2, S3, S4, S6, S7, S8 and S9) source
`test/spikes/lib/factorio-native-lock.sh`. They hold one per-user kernel file
lock for the whole run, so parallel sessions queue instead of racing a
start-time `pgrep` check, and cleanup signals only the process groups the
script started instead of running a host-wide `pkill factorio`. A native
spike refuses to start if a Factorio process exists outside the lock.

Set `KUBETORIO_FACTORIO_LOCK` to override the lock file (default
`/tmp/kubetorio-factorio-native-<uid>.lock`) or
`KUBETORIO_FACTORIO_LOCK_TIMEOUT` to bound the wait in seconds (default 0,
wait forever). The lock file may remain after a run; its existence is not the
lock. Docker-based spikes do not take it.
