package book

import (
	"errors"
	"fmt"
	"io"
)

var ErrTooLarge = errors.New("book exceeds size limit")

func CopyLimited(dst io.Writer, src io.Reader, length int64) (int64, error) {
	if length > MaxSize {
		return 0, fmt.Errorf("%w: %d bytes advertised", ErrTooLarge, length)
	}
	size, err := io.Copy(dst, io.LimitReader(src, MaxSize+1))
	if size > MaxSize {
		return size, fmt.Errorf("%w: read %d bytes", ErrTooLarge, size)
	}
	if err != nil {
		return size, fmt.Errorf("copy download after %d bytes: %w", size, err)
	}
	return size, nil
}
