//go:build !unix

package telemetry

// OpenLiveSink is unavailable on platforms without inherited Unix descriptors.
func OpenLiveSink(string) (func(Observation), func()) { return nil, func() {} }
