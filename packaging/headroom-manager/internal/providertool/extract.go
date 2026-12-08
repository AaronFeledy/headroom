package providertool

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
)

// maxTarPadding bounds the zero blocks a tar writer may leave after its
// end-of-archive marker (a 20-block record, generously).
const maxTarPadding = 1 << 20

// inflateAllowance is what the decompressed stream may hold beyond the
// executable: its tar headers and the end padding.
const inflateAllowance = maxTarPadding + 64<<10

var errInflatedTooLarge = errors.New("the archive inflates past its limit")

// unpack reads a release archive that holds exactly one regular file named
// tarEntryName, of 1 byte to the byte cap, and writes it to destination, which
// must not exist. Any other entry, size, or data after the archive is
// ErrArchive, and so is a stream that inflates past the cap plus
// inflateAllowance, which bounds the metadata records archive/tar consumes
// before it returns a header. A cancelled ctx stops it at the next read.
func (i Installer) unpack(ctx context.Context, archive, destination string) error {
	source, err := os.Open(archive)
	if err != nil {
		return writeFailed(err)
	}
	defer source.Close()
	compressed, err := gzip.NewReader(source)
	if err != nil {
		return ErrArchive
	}
	limit := i.byteCap()
	stream := &boundedReader{ctx: ctx, reader: compressed, remaining: limit + inflateAllowance}
	if err = unpackStream(stream, destination, limit); err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func unpackStream(stream io.Reader, destination string, limit int64) error {
	reader := tar.NewReader(stream)
	header, err := reader.Next()
	if err != nil || header.Typeflag != tar.TypeReg || header.Name != tarEntryName || header.Size < 1 || header.Size > limit {
		return ErrArchive
	}
	if err = writeExecutable(destination, io.LimitReader(reader, header.Size), header.Size); err != nil {
		return err
	}
	if _, err = reader.Next(); !errors.Is(err, io.EOF) {
		return ErrArchive
	}
	if !onlyZeros(stream) {
		return ErrArchive
	}
	return nil
}

// boundedReader stops a decompressed stream after remaining bytes, or as soon
// as ctx is done.
type boundedReader struct {
	ctx       context.Context
	reader    io.Reader
	remaining int64
}

func (b *boundedReader) Read(buffer []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	if b.remaining <= 0 {
		return 0, errInflatedTooLarge
	}
	if int64(len(buffer)) > b.remaining {
		buffer = buffer[:b.remaining]
	}
	n, err := b.reader.Read(buffer)
	b.remaining -= int64(n)
	return n, err
}

// onlyZeros consumes the rest of the decompressed stream and reports whether
// it is a valid end: a bounded run of zero bytes and a clean gzip end.
func onlyZeros(stream io.Reader) bool {
	buffer := make([]byte, 32<<10)
	var seen int64
	for {
		n, err := stream.Read(buffer)
		for _, b := range buffer[:n] {
			if b != 0 {
				return false
			}
		}
		if seen += int64(n); seen > maxTarPadding {
			return false
		}
		if errors.Is(err, io.EOF) {
			return true
		}
		if err != nil {
			return false
		}
	}
}

// writeExecutable creates destination exclusively, protects it, and copies
// exactly size bytes into it. The caller syncs it once its mode is final.
func writeExecutable(destination string, content io.Reader, size int64) error {
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return writeFailed(err)
	}
	defer file.Close()
	if err = securePrivateFile(destination); err != nil {
		return err
	}
	sink := &fileSink{file: file}
	written, err := io.Copy(sink, content)
	if sink.err != nil {
		return writeFailed(sink.err)
	}
	if err != nil || written != size {
		return ErrArchive
	}
	if err = file.Close(); err != nil {
		return writeFailed(err)
	}
	return nil
}

// fileSink keeps a write failure apart from a read failure in io.Copy.
type fileSink struct {
	file *os.File
	err  error
}

func (s *fileSink) Write(data []byte) (int, error) {
	n, err := s.file.Write(data)
	if err != nil {
		s.err = err
	}
	return n, err
}
