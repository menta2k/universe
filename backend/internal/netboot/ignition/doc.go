// Package ignition renders Flatcar Container Linux Ignition install/target
// configs from Butane templates (variant flatcar 1.1.0 → Ignition spec 3.4.0).
// It never returns partial documents: any Butane translation warning or error
// fails the render (FR-013).
package ignition
