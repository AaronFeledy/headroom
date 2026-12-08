package providertool_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"strings"
	"testing"
)

type tarEntry struct {
	name, link string
	flag       byte
	body       []byte
}

// tarGz builds a gzip-compressed tar archive, with trailing bytes after the
// end-of-archive marker inside the gzip stream.
func tarGz(t *testing.T, entries []tarEntry, trailing []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	compressed := gzip.NewWriter(&buffer)
	archive := tar.NewWriter(compressed)
	for _, entry := range entries {
		header := &tar.Header{Name: entry.name, Typeflag: entry.flag, Linkname: entry.link, Mode: 0o755, Size: int64(len(entry.body))}
		if entry.flag != tar.TypeReg {
			header.Size = 0
		}
		if err := archive.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := archive.Write(entry.body); err != nil && entry.flag == tar.TypeReg {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := compressed.Write(trailing); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// paxPaddedArchive is a gzip-compressed tar that holds a valid antigravity
// entry preceded by records consecutive PAX extended headers of about 900 KiB
// each, which archive/tar consumes before it returns the entry's header.
func paxPaddedArchive(t *testing.T, payload []byte, records int) []byte {
	t.Helper()
	var raw bytes.Buffer
	value := strings.Repeat("x", 900<<10)
	body := " comment=" + value + "\n"
	length := len(body) + 1
	for len(fmt.Sprint(length))+len(body) != length {
		length = len(fmt.Sprint(length)) + len(body)
	}
	record := []byte(fmt.Sprint(length) + body)
	for range records {
		block := make([]byte, 512)
		copy(block[0:], "PaxHeaders/antigravity")
		copy(block[100:], "0000644\x00")
		copy(block[108:], "0000000\x00")
		copy(block[116:], "0000000\x00")
		copy(block[124:], fmt.Sprintf("%011o\x00", len(record)))
		copy(block[136:], "00000000000\x00")
		block[156] = 'x'
		copy(block[257:], "ustar\x0000")
		copy(block[148:156], "        ")
		sum := 0
		for _, b := range block {
			sum += int(b)
		}
		copy(block[148:], fmt.Sprintf("%06o\x00 ", sum))
		raw.Write(block)
		raw.Write(record)
		raw.Write(make([]byte, (512-len(record)%512)%512))
	}
	archive := tar.NewWriter(&raw)
	if err := archive.WriteHeader(&tar.Header{Name: "antigravity", Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(payload))}); err != nil {
		t.Fatal(err)
	}
	if _, err := archive.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write(raw.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes()
}
