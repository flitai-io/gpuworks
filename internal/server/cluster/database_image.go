package cluster

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
)

// maxDatabaseImageBytes is the largest database a member's image is read of.
// Every member holds the database in memory, and rebuilding a cluster from a
// backup loads all of it.
const maxDatabaseImageBytes = 3 << 30

// databaseImageBuffer is the memory one read of an image takes.
const databaseImageBuffer = 1 << 20

// Message types and the DUMP schemas of the database port.
const (
	databaseImageRequest  = 15 // DUMP
	databaseImageResponse = 9  // FILES
	databaseImageFailure  = 0  // FAILURE

	// databaseImageWhole answers with one message that holds the files:
	// their number, and for each its name, size and bytes.
	databaseImageWhole = 0
	// databaseImageParts answers with a sequence of messages, each the size
	// of the image, the offset of the part and its bytes. The part that
	// reaches the size is the last one.
	databaseImageParts = 1

	// databaseImageUnknownSchema is the failure code (DQLITE_PARSE) of a
	// member whose database process does not know the requested schema.
	databaseImageUnknownSchema = 1005
)

// ReadDatabaseImage writes the named database as the member at address holds
// it to a new file at path: one SQLite file image that contains every write
// that member has applied and no part of an unfinished one. The member copies
// the image from a snapshot of its pages, so writers are not held while it is
// read. The image says nothing about how far the member is behind its leader; a
// caller that needs the cluster's state reads it from the leader between two
// quorum proofs. The bytes go to the file as they arrive, so memory use does
// not grow with the database. When it fails there is no file at path, unless
// there was one before. The supplied dial must authenticate and pin the
// intended member transport.
func ReadDatabaseImage(ctx context.Context, address, name string, dial func(context.Context, string) (net.Conn, error), path string) (result error) {
	if dial == nil {
		return errors.New("a database image requires an authenticated dialer")
	}
	if address == "" || name == "" {
		return errors.New("a database image requires a member address and a database name")
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() {
		result = errors.Join(result, file.Close())
		if result != nil {
			result = errors.Join(result, os.Remove(path))
		}
	}()
	err = requestDatabaseImage(ctx, address, name, dial, databaseImageParts, file)
	if wholeDatabaseImageOnly(err) {
		// A member that does not know the schema says so before any part.
		// After one the file is no place for another answer.
		if written, seekErr := file.Seek(0, io.SeekCurrent); seekErr != nil || written != 0 {
			return errors.Join(err, seekErr)
		}
		err = requestDatabaseImage(ctx, address, name, dial, databaseImageWhole, file)
	}
	return err
}

// wholeDatabaseImageOnly reports whether err is the answer of a member that
// sends its database in one message only.
//
// compat: until v26.12 database processes that do not know the DUMP schema of
// an image in parts.
func wholeDatabaseImageOnly(err error) bool {
	var failure *NodeFailure
	return errors.As(err, &failure) && failure.Code == databaseImageUnknownSchema
}

// requestDatabaseImage asks for the image in the given schema on a connection
// of its own and writes it to out. Nothing is written when the member answers
// with a failure at once.
func requestDatabaseImage(ctx context.Context, address, name string, dial func(context.Context, string) (net.Conn, error), schema byte, out io.Writer) (result error) {
	conn, err := dial(ctx, address)
	if err != nil || conn == nil {
		if err == nil {
			err = errors.New("database image dial returned no connection")
		}
		if conn != nil {
			err = errors.Join(err, conn.Close())
		}
		return errors.Join(err, ctx.Err())
	}
	// Cancellation closes the connection, which ends a blocked read. The
	// return waits for that close.
	var once sync.Once
	var closeErr error
	closeConn := func() { once.Do(func() { closeErr = conn.Close() }) }
	closed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(closed)
		closeConn()
	})
	defer func() {
		if !stop() {
			<-closed
		}
		closeConn()
		result = errors.Join(result, ctx.Err(), closeErr)
	}()

	body := paddedDatabaseText(name)
	// Handshake of protocol version 1, then the request.
	request := binary.LittleEndian.AppendUint64(nil, 1)
	request = binary.LittleEndian.AppendUint32(request, uint32(len(body)/8))
	request = append(request, databaseImageRequest, schema, 0, 0)
	request = append(request, body...)
	if _, err := conn.Write(request); err != nil {
		return fmt.Errorf("write database image request: %w", err)
	}
	image := &databaseImageWriter{out: out}
	if schema == databaseImageWhole {
		return image.readWhole(conn, name)
	}
	return image.readParts(conn)
}

// paddedDatabaseText is a text as the database port encodes it: zero
// terminated and padded to whole words.
func paddedDatabaseText(text string) []byte {
	return append([]byte(text), make([]byte, 8-len(text)%8)...)
}

// databaseImageWriter copies an image from the answers of a member to out.
type databaseImageWriter struct {
	out     io.Writer
	buffer  []byte
	written uint64
}

// databaseImageBody reads a message header and returns the length of the body
// that follows. A failure is read whole and returned as an error.
func databaseImageBody(conn io.Reader, schema byte) (uint64, error) {
	var header [8]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil {
		return 0, fmt.Errorf("read database image header: %w", err)
	}
	size := uint64(binary.LittleEndian.Uint32(header[:4])) * 8
	kind, answered, extra := header[4], header[5], binary.LittleEndian.Uint16(header[6:])
	if kind == databaseImageFailure && answered == 0 && extra == 0 {
		if size == 0 || size > quorumProofMaxBody {
			return 0, errors.New("database image failure is outside its size bound")
		}
		body := make([]byte, size)
		if _, err := io.ReadFull(conn, body); err != nil {
			return 0, fmt.Errorf("read database image failure: %w", err)
		}
		return 0, decodeClusterFailure(body, "database image")
	}
	if kind != databaseImageResponse || answered != schema || extra != 0 {
		return 0, fmt.Errorf("unsupported database image response type %d schema %d extra %d", kind, answered, extra)
	}
	return size, nil
}

// readParts reads the parts of an image until the last one.
func (w *databaseImageWriter) readParts(conn io.Reader) error {
	var total uint64
	for first := true; first || w.written < total; first = false {
		size, err := databaseImageBody(conn, databaseImageParts)
		if err != nil {
			return err
		}
		if size <= 16 {
			return errors.New("database image part holds no data")
		}
		partTotal, err := databaseImageWord(conn)
		if err != nil {
			return err
		}
		offset, err := databaseImageWord(conn)
		if err != nil {
			return err
		}
		if first {
			total = partTotal
			if err := checkDatabaseImageSize(total); err != nil {
				return err
			}
		}
		size -= 16
		if partTotal != total || offset != w.written || size > total-w.written {
			return errors.New("database image parts do not follow each other")
		}
		if err := w.copy(conn, size); err != nil {
			return err
		}
	}
	return nil
}

// readWhole reads the message that holds the database and its write-ahead log.
// The log must be empty: frames beside the image would be writes the image does
// not contain.
func (w *databaseImageWriter) readWhole(conn io.Reader, name string) error {
	size, err := databaseImageBody(conn, databaseImageWhole)
	if err != nil {
		return err
	}
	// The body holds exactly the two files.
	image, log := paddedDatabaseText(name), paddedDatabaseText(name+"-wal")
	around := uint64(8 + len(image) + 8 + len(log) + 8)
	files, err := databaseImageWord(conn)
	if err != nil {
		return err
	}
	if files != 2 || size < around {
		return errors.New("database image answer does not hold a database and its write-ahead log")
	}
	total, err := databaseImageFile(conn, image)
	if err != nil {
		return err
	}
	if total > size-around {
		return errors.New("database image is longer than its message")
	}
	if err := checkDatabaseImageSize(total); err != nil {
		return err
	}
	if err := w.copy(conn, total); err != nil {
		return err
	}
	frames, err := databaseImageFile(conn, log)
	if err != nil {
		return err
	}
	if frames != 0 || total != size-around {
		return errors.New("database image came with write-ahead log frames; it is not a complete image")
	}
	return nil
}

// databaseImageFile reads the name of a file, which must be the padded text
// want, and returns the size that follows it.
func databaseImageFile(conn io.Reader, want []byte) (uint64, error) {
	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil {
		return 0, fmt.Errorf("read database image file name: %w", err)
	}
	if !bytes.Equal(got, want) {
		return 0, errors.New("database image answer holds an unexpected file")
	}
	return databaseImageWord(conn)
}

func databaseImageWord(conn io.Reader) (uint64, error) {
	var word [8]byte
	if _, err := io.ReadFull(conn, word[:]); err != nil {
		return 0, fmt.Errorf("read database image: %w", err)
	}
	return binary.LittleEndian.Uint64(word[:]), nil
}

// checkDatabaseImageSize refuses an image before any of it is written. Pages
// are at least 512 bytes, and every message is made of whole words.
func checkDatabaseImageSize(total uint64) error {
	if total > maxDatabaseImageBytes {
		return fmt.Errorf("the database is %d bytes; at most %d can be read as one image", total, uint64(maxDatabaseImageBytes))
	}
	if total < 512 || total%512 != 0 {
		return errors.New("database image is not a SQLite database")
	}
	return nil
}

// copy writes the next size bytes to the image. The first ones must be the
// header of a SQLite database.
func (w *databaseImageWriter) copy(conn io.Reader, size uint64) error {
	if w.buffer == nil {
		w.buffer = make([]byte, databaseImageBuffer)
	}
	for size > 0 {
		chunk := w.buffer[:min(size, databaseImageBuffer)]
		if _, err := io.ReadFull(conn, chunk); err != nil {
			return fmt.Errorf("read database image: %w", err)
		}
		if w.written == 0 && !bytes.HasPrefix(chunk, []byte("SQLite format 3\x00")) {
			return errors.New("database image is not a SQLite database")
		}
		if _, err := w.out.Write(chunk); err != nil {
			return fmt.Errorf("write database image: %w", err)
		}
		w.written += uint64(len(chunk))
		size -= uint64(len(chunk))
	}
	return nil
}
