// Package render turns the Kubernetes model and the deterministic layout
// into the desired Factorio world: namespace zones and the entities that
// belong in them. It is a pure transformation; the world reconciler decides
// how to apply the result.
//
// Entity keys follow spec 6.2: <kind>/<uid>, with a namespace/name fallback
// for synthetic objects that have no UID. Every player-visible string is
// formatted here, in the bridge, so the mod stays a dumb renderer.
package render
