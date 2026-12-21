// Package scriptrun renders the host-side script runner for the script
// repository (005): a minimal bash + curl unit, driven by a systemd timer,
// staged on a provisioned host via the existing first-boot machinery. On each
// tick the runner asks Universe for its pending script assignments, fetches
// and SHA-256-verifies each script against the fingerprint the server pinned,
// runs the verified bytes, and posts the result back. It never runs unverified
// bytes (Constitution III) and records a local done-marker so a crash never
// re-runs a finished (assignment, version) item.
package scriptrun
