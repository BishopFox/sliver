//go:build !windows

package shell

import "io"

type filterReader struct {
	reader io.Reader
}

func newFilterReader(reader io.Reader) *filterReader {
	return &filterReader{reader}
}

func (r *filterReader) Read(data []byte) (int, error) {
	return r.reader.Read(data)
}
