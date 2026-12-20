package bootfiles

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"

	"github.com/menta2k/universe/backend/tests/fakeubuntu"
)

func testDisk() []byte {
	raw := make([]byte, 32<<16)
	for i := range raw {
		if (i>>16)%4 != 3 {
			raw[i] = byte(i * 7 >> (i >> 16 % 5))
		}
	}
	return raw
}

func TestConvertQcow2MatchesDisk(t *testing.T) {
	raw := testDisk()
	src := fakeubuntu.QCOW2(raw)
	var packed bytes.Buffer
	n, err := ConvertQcow2(context.Background(), bytes.NewReader(src), int64(len(src)), &packed)
	if err != nil || n != int64(len(raw)) {
		t.Fatalf("size = %d, %v", n, err)
	}
	r, err := zstd.NewReader(&packed)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, raw) {
		t.Errorf("content differs (%d bytes, %v)", len(got), err)
	}
}

func TestConvertQcow2Rejects(t *testing.T) {
	be := binary.BigEndian
	for want, mut := range map[string]func(b []byte) []byte{
		"not a qcow2": func(b []byte) []byte { b[0] = 'x'; return b },
		"version 4":   func(b []byte) []byte { be.PutUint32(b[4:], 4); return b },
		"backing file": func(b []byte) []byte {
			be.PutUint64(b[8:], 512)
			be.PutUint32(b[16:], 11)
			copy(b[512:], "/etc/passwd")
			return b
		},
		"cluster size":       func(b []byte) []byte { be.PutUint32(b[20:], 40); return b },
		"size of":            func(b []byte) []byte { be.PutUint64(b[24:], 16<<30+512); return b },
		"encrypted":          func(b []byte) []byte { be.PutUint32(b[32:], 1); return b },
		"outside the file":   func(b []byte) []byte { be.PutUint32(b[36:], 1<<31); return b },
		"snapshots":          func(b []byte) []byte { be.PutUint32(b[60:], 1); return b },
		"external data file": func(b []byte) []byte { be.PutUint64(b[72:], 1<<2); return b },
		"features":           func(b []byte) []byte { be.PutUint64(b[72:], 1<<1); return b },
		"too short":          func(b []byte) []byte { return b[:50] },
	} {
		src := mut(fakeubuntu.QCOW2(testDisk()))
		_, err := ConvertQcow2(context.Background(), bytes.NewReader(src), int64(len(src)), io.Discard)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
	// Disk sizes: negative when read as signed, zero, and not whole sectors.
	for _, size := range []uint64{1 << 63, 0, 1000} {
		src := fakeubuntu.QCOW2(testDisk())
		be.PutUint64(src[24:], size)
		if _, err := ConvertQcow2(context.Background(), bytes.NewReader(src), int64(len(src)), io.Discard); err == nil {
			t.Errorf("disk size %d accepted", size)
		}
	}
}

func TestConvertQcow2EndsEarly(t *testing.T) {
	src := fakeubuntu.QCOW2(testDisk())
	for _, cut := range []int{len(src) - 1<<16, len(src) / 2} {
		if _, err := ConvertQcow2(context.Background(), bytes.NewReader(src[:cut]), int64(cut), io.Discard); err == nil {
			t.Errorf("accepted a file cut to %d of %d bytes", cut, len(src))
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ConvertQcow2(ctx, bytes.NewReader(src), int64(len(src)), io.Discard); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

type heapWatch struct{ peak uint64 }

func (h *heapWatch) Write(p []byte) (int, error) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	h.peak = max(h.peak, m.HeapAlloc)
	return len(p), nil
}

// A 2 GiB disk must not need memory in proportion to its size.
func TestConvertQcow2MemoryStaysFlat(t *testing.T) {
	src := fakeubuntu.QCOW2(make([]byte, 8<<16)) // all empty: only tables
	const size = 2 << 30
	entries := size >> 16 / 8192
	grown := make([]byte, (2+entries)<<16)
	copy(grown, src[:1<<16])
	binary.BigEndian.PutUint64(grown[24:], size)
	binary.BigEndian.PutUint32(grown[36:], uint32(entries))
	for i := range entries {
		binary.BigEndian.PutUint64(grown[1<<16+8*i:], uint64((2+i)<<16))
	}
	var w heapWatch
	runtime.GC()
	if n, err := ConvertQcow2(context.Background(), bytes.NewReader(grown), int64(len(grown)), &w); err != nil || n != size {
		t.Fatalf("%d, %v", n, err)
	}
	if w.peak == 0 || w.peak > 200<<20 {
		t.Errorf("peak heap = %d MiB", w.peak>>20)
	}
}
