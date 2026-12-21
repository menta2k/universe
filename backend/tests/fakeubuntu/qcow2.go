// Package fakeubuntu imitates, for tests, the parts of Ubuntu's image and
// package servers that netbootd mirrors, signed with throwaway keys.
package fakeubuntu

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
)

const (
	clusterBits = 16
	cluster     = 1 << clusterBits
)

// QCOW2 returns raw as a version 3 qcow2 file. Clusters of zeros are left
// out, and every second other cluster is compressed. len(raw) must be a
// multiple of 64 KiB.
func QCOW2(raw []byte) []byte {
	clusters := len(raw) / cluster
	const entries = cluster / 8
	l1 := (clusters + entries - 1) / entries
	// Layout: header, L1 table, L2 tables, data.
	out := make([]byte, cluster*(2+l1))
	copy(out, "QFI\xfb")
	be := binary.BigEndian
	be.PutUint32(out[4:], 3)
	be.PutUint32(out[20:], clusterBits)
	be.PutUint64(out[24:], uint64(len(raw)))
	be.PutUint32(out[36:], uint32(l1)) // #nosec G115 -- small test disks
	be.PutUint64(out[40:], cluster)
	be.PutUint32(out[96:], 4)
	be.PutUint32(out[100:], 104)
	for i := range l1 {
		be.PutUint64(out[cluster+8*i:], uint64(cluster*(2+i))|1<<63) // #nosec G115
	}
	for i := range clusters {
		data := raw[i*cluster : (i+1)*cluster]
		if len(bytes.Trim(data, "\x00")) == 0 {
			continue
		}
		at := uint64(len(out))
		entry := at | 1<<63
		if i%2 == 1 {
			packed := deflate(data)
			if len(packed) < cluster {
				// len(packed) is in [1, cluster) here, so the conversion cannot
				// overflow uint64.
				sectors := uint64(len(packed)-1) / 512 // #nosec G115 -- bounded by cluster, non-negative
				entry = at | sectors<<(62-(clusterBits-8)) | 1<<62
				data = append(packed, make([]byte, cluster-len(packed))...)
			}
		}
		be.PutUint64(out[cluster*2+8*i:], entry)
		out = append(out, data...)
	}
	return out
}

func deflate(data []byte) []byte {
	var b bytes.Buffer
	w, err := flate.NewWriter(&b, flate.BestSpeed)
	if err != nil {
		panic(err)
	}
	_, _ = w.Write(data)
	_ = w.Close()
	return b.Bytes()
}
