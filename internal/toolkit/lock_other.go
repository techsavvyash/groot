//go:build !linux && !darwin

package toolkit

func lockToolkitCache(_, _ string) (func(), error) {
	return func() {}, nil
}
