package udf

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

// shortReaderAt serves data but stops after limit bytes with io.EOF, as a
// file that is shorter than the size the caller declared.
type shortReaderAt struct {
	data  []byte
	limit int64
}

func (s shortReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off >= s.limit {
		return 0, io.EOF
	}
	n := copy(p, s.data[off:min(s.limit, int64(len(s.data)))])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// failReaderAt fails every read with err.
type failReaderAt struct{ err error }

func (f failReaderAt) ReadAt([]byte, int64) (int, error) { return 0, f.err }

// eofAtEndReaderAt returns io.EOF together with a full read that ends at
// the end of the data, which io.ReaderAt allows.
type eofAtEndReaderAt struct{ data []byte }

func (e eofAtEndReaderAt) ReadAt(p []byte, off int64) (int, error) {
	n := copy(p, e.data[off:])
	if off+int64(n) == int64(len(e.data)) {
		return n, io.EOF
	}
	return n, nil
}

func TestReader_ShortRead(t *testing.T) {
	data := make([]byte, 8*sectorSize)
	for i := range data {
		data[i] = byte(i / sectorSize)
	}

	t.Run("negative size", func(t *testing.T) {
		if _, err := newReader(bytes.NewReader(data), -1); err == nil {
			t.Fatal("newReader accepted size -1")
		}
	})

	t.Run("sectors", func(t *testing.T) {
		rd, err := newReader(bytes.NewReader(data), int64(len(data))+100)
		if err != nil {
			t.Fatal(err)
		}
		if rd.sectors != 8 {
			t.Errorf("sectors = %d, want 8 (a partial trailing sector is no sector)", rd.sectors)
		}
	})

	t.Run("read", func(t *testing.T) {
		rd, err := newReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		b, err := rd.readSectors(3, 2, "test", "S")
		if err != nil {
			t.Fatal(err)
		}
		if len(b) != 2*sectorSize || b[0] != 3 || b[sectorSize] != 4 {
			t.Errorf("readSectors(3, 2) = %d bytes starting %d, %d", len(b), b[0], b[sectorSize])
		}
	})

	t.Run("EOF with a full read at the end", func(t *testing.T) {
		rd, err := newReader(eofAtEndReaderAt{data}, int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rd.readSectors(7, 1, "test", "S"); err != nil {
			t.Errorf("full read with io.EOF: %v", err)
		}
	})

	corrupt := func(t *testing.T, err error, wantOff int64) {
		t.Helper()
		var ce *CorruptError
		if !errors.As(err, &ce) {
			t.Fatalf("error %v is not a *CorruptError", err)
		}
		if !errors.Is(err, ErrCorrupt) || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("error %v does not match ErrCorrupt and io.ErrUnexpectedEOF", err)
		}
		if ce.Structure != "test structure" || ce.Section != "test section" || ce.Offset != wantOff {
			t.Errorf("got Structure %q Section %q Offset %d, want test structure, test section, %d",
				ce.Structure, ce.Section, ce.Offset, wantOff)
		}
	}

	t.Run("beyond the image", func(t *testing.T) {
		rd, err := newReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		_, err = rd.readSectors(7, 2, "test structure", "test section")
		corrupt(t, err, 7*sectorSize)
		_, err = rd.readSectors(1<<62, 1, "test structure", "test section")
		var ce *CorruptError
		if !errors.As(err, &ce) || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("sector 2^62: %v", err)
		}
	})

	t.Run("beyond the declared size", func(t *testing.T) {
		// The reader holds 8 sectors, the caller declares 6.
		rd, err := newReader(bytes.NewReader(data), 6*sectorSize)
		if err != nil {
			t.Fatal(err)
		}
		_, err = rd.readSectors(5, 2, "test structure", "test section")
		corrupt(t, err, 5*sectorSize)
		if _, err := rd.readSectors(5, 1, "test structure", "test section"); err != nil {
			t.Errorf("last declared sector: %v", err)
		}
	})

	t.Run("short reader", func(t *testing.T) {
		// The caller declares 8 sectors, the reader ends inside sector 5.
		rd, err := newReader(shortReaderAt{data, 5*sectorSize + 10}, int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		_, err = rd.readSectors(4, 2, "test structure", "test section")
		corrupt(t, err, 4*sectorSize)
	})

	t.Run("other reader error", func(t *testing.T) {
		boom := errors.New("boom")
		rd, err := newReader(failReaderAt{boom}, int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		_, err = rd.readSectors(2, 1, "test structure", "test section")
		if !errors.Is(err, boom) {
			t.Fatalf("error %v does not wrap the reader's error", err)
		}
		if errors.Is(err, ErrCorrupt) {
			t.Errorf("reader failure %v matches ErrCorrupt", err)
		}
		if want := "udf: read at 4096: boom"; err.Error() != want {
			t.Errorf("error %q, want %q", err, want)
		}
	})
}
