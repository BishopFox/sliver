//go:build !windows

package shell

import "io"

func newFilterReader(reader io.Reader) io.Reader {
	return reader
}
