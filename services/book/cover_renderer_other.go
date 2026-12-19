//go:build !windows && (!darwin || !cgo || ios)

package book

import "errors"

func renderNativeCover(string) ([]byte, error) {
	return nil, errors.New("native PDF rendering unavailable")
}
