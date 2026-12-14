// Package bounded reads files and streams with an upper limit on their size,
// so that a huge or endless input cannot make mgit use all the memory
// (coding standard, rule 3). Every file mgit reads goes through it.
package bounded

import (
	"errors"
	"fmt"
	"io"
	"os"
)

// TooLargeError is the error for an input larger than the limit, so that a
// caller can tell it from the others with errors.As.
type TooLargeError struct {
	Name  string // what the input is: a file's path, or what ReadAll was told
	Limit int64
}

func (e *TooLargeError) Error() string {
	return fmt.Sprintf("%s is larger than %d bytes", e.Name, e.Limit)
}

// ReadAll reads r to the end, refusing more than limit bytes with a
// *TooLargeError. name says what r is, for the error message.
func ReadAll(r io.Reader, limit int64, name string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, &TooLargeError{Name: name, Limit: limit}
	}
	return data, nil
}

// ReadFile reads a whole file, refusing one larger than limit bytes with a
// *TooLargeError. When the file cannot be opened, the error is os.Open's,
// so errors.Is(err, os.ErrNotExist) still tells that it does not exist.
func ReadFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	data, readErr := ReadAll(f, limit, path)
	if err := errors.Join(readErr, f.Close()); err != nil {
		return nil, err
	}
	return data, nil
}
