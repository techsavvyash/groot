//go:build !linux && !darwin

package cli

func lockLayout(string, bool) (func(), error) {
	return func() {}, nil
}
