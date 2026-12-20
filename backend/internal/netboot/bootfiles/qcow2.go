package bootfiles

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/klauspost/compress/zstd"
	"github.com/lima-vm/go-qcow2reader/image"
	"github.com/lima-vm/go-qcow2reader/image/qcow2"
)

const (
	maxDiskBytes      = 16 << 30
	qcow2HeaderV3     = 104
	qcow2Sector       = 512
	qcow2ExternalData = 1 << 2 // incompatible feature: data in another file
	qcow2Compression  = 1 << 3 // incompatible feature: compression type is set
)

// checkQcow2 reads the header of a qcow2 file and returns the size of its
// disk. It runs before the qcow2 library, which opens a backing file named in
// the header by itself: an image could point at any file of this server.
func checkQcow2(r io.ReaderAt, fileSize int64) (int64, error) {
	h := make([]byte, qcow2HeaderV3)
	if _, err := r.ReadAt(h, 0); err != nil {
		return 0, fmt.Errorf("qcow2 header: file is too short: %w", err)
	}
	be := binary.BigEndian
	version, bits := be.Uint32(h[4:]), be.Uint32(h[20:])
	disk, l1Size, l1Offset := be.Uint64(h[24:]), uint64(be.Uint32(h[36:])), be.Uint64(h[40:])
	var features uint64
	if version == 3 {
		features = be.Uint64(h[72:])
	}
	switch {
	case string(h[:4]) != "QFI\xfb":
		return 0, errors.New("not a qcow2 file")
	case version != 2 && version != 3:
		return 0, fmt.Errorf("qcow2 version %d is not supported", version)
	case be.Uint64(h[8:]) != 0:
		return 0, errors.New("qcow2 file refers to a backing file")
	case features&qcow2ExternalData != 0:
		return 0, errors.New("qcow2 file refers to an external data file")
	case features&^qcow2Compression != 0:
		return 0, fmt.Errorf("qcow2 features %#x are not supported", features)
	case be.Uint32(h[32:]) != 0:
		return 0, errors.New("qcow2 file is encrypted")
	case be.Uint32(h[60:]) != 0:
		return 0, errors.New("qcow2 file has snapshots")
	case bits < 9 || bits > 21:
		return 0, fmt.Errorf("qcow2 cluster size 2^%d is not supported", bits)
	case disk == 0 || disk > maxDiskBytes || disk%qcow2Sector != 0:
		return 0, fmt.Errorf("qcow2 disk size of %d bytes is not supported", disk)
	case l1Offset > uint64(fileSize) || l1Size*8 > uint64(fileSize)-l1Offset: // #nosec G115 -- a file's size
		return 0, errors.New("qcow2 table is outside the file")
	}
	return int64(disk), nil
}

// ConvertQcow2 writes the disk inside a qcow2 file to dst, compressed with
// zstd, and returns the size of the disk. It streams.
func ConvertQcow2(ctx context.Context, src io.ReaderAt, srcSize int64, dst io.Writer) (int64, error) {
	disk, err := checkQcow2(src, srcSize)
	if err != nil {
		return 0, err
	}
	noBacking := func(io.ReaderAt, image.Type) (image.Image, error) {
		return nil, errors.New("backing files are not supported")
	}
	img, err := qcow2.Open(io.NewSectionReader(src, 0, srcSize), noBacking)
	if err != nil {
		return 0, fmt.Errorf("open qcow2: %w", err)
	}
	if err := img.Readable(); err != nil {
		return 0, fmt.Errorf("read qcow2: %w", err)
	}
	// Two workers: a conversion must not starve the boot services.
	enc, err := zstd.NewWriter(dst, zstd.WithEncoderConcurrency(2))
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(enc, ctxReader{ctx, io.NewSectionReader(img, 0, disk)})
	if cerr := enc.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, fmt.Errorf("convert qcow2: %w", err)
	}
	if n != disk {
		return 0, fmt.Errorf("convert qcow2: got %d of %d bytes", n, disk)
	}
	return disk, nil
}

// ctxReader stops reading once its context ends.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
