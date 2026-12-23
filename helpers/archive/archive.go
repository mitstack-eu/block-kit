// Package archive, an optional helper, reads a gzipped tar from outside in memory, such as a release's file, writing none of it to disk and unpacking no more than MaxUnpacked; the caller gives its download the limit MaxPacked.
package archive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
)

const (
	MaxPacked   = 32 << 20
	MaxUnpacked = 64 << 20
)

var ErrTooLarge = fmt.Errorf("the archive unpacks past %d MiB", MaxUnpacked>>20)

// Read hands each entry to each in the archive's order, whose content is readable until each returns, and fails with ErrTooLarge when the unzipped tar or the sum of its entries' sizes passes MaxUnpacked, with each's own error, or when the archive is damaged or cut short, which only its very end proves, so a caller uses nothing it kept from a failed Read.
func Read(packed []byte, each func(header *tar.Header, content io.Reader) error) error {
	unzipped, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return fmt.Errorf("archive: %w", err)
	}
	limited := &io.LimitedReader{R: unzipped, N: MaxUnpacked + 1}
	err = readEntries(tar.NewReader(limited), each)
	if err == nil {
		_, err = io.Copy(io.Discard, limited)
	}
	if limited.N <= 0 {
		return ErrTooLarge
	}
	return err
}

// readEntries holds the sum of the entries' sizes to a limit of its own, since the tar reader fills a sparse entry's holes itself and they never pass through the unzipped stream, and refuses a size below zero, which that reader lets through on a folder or a link and which would give room back.
func readEntries(entries *tar.Reader, each func(header *tar.Header, content io.Reader) error) error {
	room := int64(MaxUnpacked)
	for {
		header, err := entries.Next()
		switch {
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return fmt.Errorf("archive: %w", err)
		case header.Size < 0:
			return fmt.Errorf("archive: %w", tar.ErrHeader)
		case header.Size > room:
			return ErrTooLarge
		}
		room -= header.Size
		if err := each(header, entries); err != nil {
			return err
		}
	}
}
