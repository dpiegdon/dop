//go:build !linux

package sample

import "errors"

const maxAddress = 64

func readContained(string, string, int64) ([]byte, error) {
	return nil, errors.ErrUnsupported
}
