//go:build race

package app

// raceEnabled: built with -race, which slows the fold several times over.
const raceEnabled = true
