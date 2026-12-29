//go:build security && race

package security

// raceEnabled builds the service binaries with -race too, so a data race the
// attacks trigger inside a service fails the suite.
const raceEnabled = true
