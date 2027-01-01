//go:build !linux && !darwin

package cli

func lockLayout(bool) (func(), error) {
	return func() {}, nil
}
