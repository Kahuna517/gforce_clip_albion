package replay

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"
)

// Duration reads only the movie header, skipping even multi-gigabyte video data.
func Duration(r io.ReaderAt, size int64) (time.Duration, error) {
	for _, name := range []string{"moov", "mvhd"} {
		box, err := findBox(r, size, name)
		if err != nil {
			return 0, err
		}
		r, size = box, box.Size()
	}
	var b [32]byte
	if _, err := r.ReadAt(b[:20], 0); err != nil {
		return 0, err
	}
	var ticks uint64
	var scale uint32
	switch b[0] {
	case 0:
		scale = binary.BigEndian.Uint32(b[12:])
		ticks = uint64(binary.BigEndian.Uint32(b[16:]))
	case 1:
		if _, err := r.ReadAt(b[20:], 20); err != nil {
			return 0, err
		}
		scale = binary.BigEndian.Uint32(b[20:])
		ticks = binary.BigEndian.Uint64(b[24:])
	default:
		return 0, fmt.Errorf("unsupported MP4 movie header version %d", b[0])
	}
	if scale == 0 || ticks == 0 || ticks > 86400*uint64(scale) {
		return 0, errors.New("invalid MP4 duration")
	}
	return time.Duration(float64(ticks) / float64(scale) * float64(time.Second)), nil
}

func findBox(r io.ReaderAt, size int64, name string) (*io.SectionReader, error) {
	var b [8]byte
	for pos := int64(0); pos < size; {
		if _, err := r.ReadAt(b[:], pos); err != nil {
			return nil, err
		}
		n := int64(binary.BigEndian.Uint32(b[:]))
		kind := string(b[4:])
		header := int64(8)
		switch n {
		case 0:
			n = size - pos
		case 1:
			if _, err := r.ReadAt(b[:], pos+8); err != nil {
				return nil, err
			}
			n = int64(binary.BigEndian.Uint64(b[:]))
			header = 16
		}
		if n < header || n > size-pos {
			return nil, errors.New("incomplete or invalid MP4 box")
		}
		if kind == name {
			return io.NewSectionReader(r, pos+header, n-header), nil
		}
		pos += n
	}
	return nil, fmt.Errorf("MP4 missing %s", name)
}
