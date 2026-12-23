// A block reads an outside archive in memory, each entry in its order, and no archive makes it hold more than the limit or passes for whole when it is damaged.
package archive_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/mitstack-eu/block-kit/helpers/archive"
)

// Each is a whole archive with a 1 GiB hole, in one of the two sparse forms Go's tar reader fills in itself, and the third has a folder of size -1 TiB before it.
const (
	gnuHole = "\x1f\x8b\b\x00\x00\x00\x00\x00\x02\xff\xca\xc8\xcfIe\xa010000031a0\x80\x00t\x1a\x93mhhfn\u0120\x10\xcc@\aPZ\\\x92X\xa4\xa0\xc00`\xc0\x10G(\xd0\u0102Q0\nF\xc1(\x80\x03\xc0\x00(\xc8>\n\x00\x06\x00\x00"
	paxHole = "\x1f\x8b\b\x00\x00\x00\x00\x00\x02\xff\xec\u04ff\n\x830\x10\x06\xf0\xccy\n\x9f\xc0~\x97D\ud4b5n.\xc5\a\xc8\x10\xa8\xc5?%i\xa1\xf4\xe9K\x15\x8auW\n\xdeo\xb9\xe3\x9b\x0e\x8e\xef)\xd6\a\x00\xb91\xe3\x04\xb0\x9c \x93\x7f\xf7)\xcfU\x06\x91lq\x9bx\u013b\v\x02\x10\xfb\xa4TRVu\x1ao.D\x9fv\xee:\x04Kr\x916\xfd\x10,\xa42\xf3\xb4w\x9d\xb7\x97\xa1\xf5R\xff\xe4\xc1\xbb66/o\t\x85.\f\x1d\x95\x91\x82\xfd\xa9\xb2\xaa\xcf\xe3\xdfNM\xebS\x1c>\x0f\u0778\xff4\u06e7\x9cHgZ$\xe0\xfe\xaf\x8e\u4b26\xe0\xa22\xc6\xd8^\xbc\a\x00,e\xb0w\x00\f\x00\x00"
	badSize = "\x1f\x8b\b\x00\x00\x00\x00\x00\x02\xffJ\xd1g\xa090\x80\x00\f\xfa?\x04 \xab\x01\x01\x06\x03CCs#\x03\x06\x05S\x06:\x80\xd2\xe2\x92\xc4\"\x05\x05\xaa{r\x88\x80\x8c\xfc\x9cTz\u013f\x99\x89\t\xaet\x80\xc964437bP\b\x1eJ\xf1O60\xc4\x11\n4\xb1`\x14\x8c\x82Q0\n\xe0\x000\x00A\x8a\x93\x88\x00\b\x00\x00"
)

func pack(t *testing.T, files fstest.MapFS) []byte {
	var out bytes.Buffer
	zipped := gzip.NewWriter(&out)
	packed := tar.NewWriter(zipped)
	if err := errors.Join(packed.AddFS(files), packed.Close(), zipped.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestRead_HandsOverEachEntryInItsOrderUntilTheCallersError(t *testing.T) {
	unwanted := errors.New("unwanted")
	var got []string
	err := archive.Read(pack(t, fstest.MapFS{"css/a.css": {Data: []byte("a")}, "css/b.css": {Data: []byte("b")}, "last": {}}), func(h *tar.Header, content io.Reader) error {
		raw, err := io.ReadAll(content)
		got = append(got, h.Name+"="+string(raw))
		return errors.Join(err, map[string]error{"css/b.css": unwanted}[h.Name])
	})
	if want := []string{"css/=", "css/a.css=a", "css/b.css=b"}; !errors.Is(err, unwanted) || !slices.Equal(got, want) {
		t.Errorf("Read = %v after handing over %q; want the caller's own error after %q", err, got, want)
	}
}

func TestRead_TakesNoArchivePastTheLimitOrDamaged(t *testing.T) {
	// The header and the end of an archive of one file take three blocks of 512 bytes.
	limit, small := &fstest.MapFile{Data: make([]byte, archive.MaxUnpacked-3*512)}, pack(t, fstest.MapFS{"a": {Data: []byte("a")}})
	for name, tc := range map[string]struct {
		packed []byte
		want   error
	}{
		"up to the limit":             {pack(t, fstest.MapFS{"a": limit}), nil},
		"past it in a later header":   {pack(t, fstest.MapFS{"a": limit, "b": {}}), archive.ErrTooLarge},
		"past it after the tar's end": {append(slices.Clip(small), pack(t, fstest.MapFS{"a": limit})...), archive.ErrTooLarge},
		"past it in a GNU hole":       {[]byte(gnuHole), archive.ErrTooLarge},
		"past it in a PAX hole":       {[]byte(paxHole), archive.ErrTooLarge},
		"a size below zero":           {[]byte(badSize), tar.ErrHeader},
		"no gzip stream":              {[]byte("not an archive"), gzip.ErrHeader},
		"cut in the middle":           {small[:len(small)/2], io.ErrUnexpectedEOF},
		"cut before its checksum":     {small[:len(small)-8], io.ErrUnexpectedEOF},
	} {
		err := archive.Read(tc.packed, func(_ *tar.Header, content io.Reader) error {
			_, err := io.Copy(io.Discard, content)
			return err
		})
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: Read = %v; want %v", name, err, tc.want)
		}
	}
}
