package cluster

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// imageFixture is a database of the given number of 4096-byte pages.
func imageFixture(pages int) []byte {
	image := make([]byte, pages*4096)
	for i := range image {
		image[i] = byte(i / 4096)
	}
	copy(image, "SQLite format 3\x00")
	return image
}

func imageMessage(kind, schema byte, body []byte) []byte {
	message := binary.LittleEndian.AppendUint32(nil, uint32(len(body)/8))
	message = append(message, kind, schema, 0, 0)
	return append(message, body...)
}

func imagePart(total, offset int, data []byte) []byte {
	body := binary.LittleEndian.AppendUint64(nil, uint64(total))
	body = binary.LittleEndian.AppendUint64(body, uint64(offset))
	return imageMessage(9, 1, append(body, data...))
}

// imageWhole is the answer of schema 0 for the database a.db.
func imageWhole(files int, image, frames []byte) []byte {
	body := binary.LittleEndian.AppendUint64(nil, uint64(files))
	body = append(body, "a.db\x00\x00\x00\x00"...)
	body = append(binary.LittleEndian.AppendUint64(body, uint64(len(image))), image...)
	body = append(body, "a.db-wal\x00\x00\x00\x00\x00\x00\x00\x00"...)
	body = append(binary.LittleEndian.AppendUint64(body, uint64(len(frames))), frames...)
	return imageMessage(9, 0, body)
}

func imageRefusal(code uint64, message string) []byte {
	return imageMessage(0, 0, append(binary.LittleEndian.AppendUint64(nil, code), paddedDatabaseText(message)...))
}

// imageMember answers one connection after another: each request must be the
// literal bytes of a DUMP of a.db in the schema the answer is for.
type imageMember struct {
	t       *testing.T
	schemas []byte
	answers [][]byte
	dials   int
	// hold keeps the connection open after the answer.
	hold bool
}

func (m *imageMember) dial(_ context.Context, address string) (net.Conn, error) {
	if address != "node.example:9001" || m.dials >= len(m.answers) {
		m.t.Errorf("unexpected dial %d of %q", m.dials+1, address)
		return nil, errors.New("unexpected dial")
	}
	schema, answer := m.schemas[m.dials], m.answers[m.dials]
	m.dials++
	client, server := net.Pipe()
	go func() {
		request := make([]byte, 24)
		if _, err := io.ReadFull(server, request); err != nil {
			m.t.Errorf("read request: %v", err)
		}
		if want := []byte{1, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 15, schema, 0, 0, 'a', '.', 'd', 'b', 0, 0, 0, 0}; !bytes.Equal(request, want) {
			m.t.Errorf("request = %v, want %v", request, want)
		}
		_, _ = server.Write(answer)
		if !m.hold {
			_ = server.Close()
		}
	}()
	return client, nil
}

func TestReadDatabaseImageWire(t *testing.T) {
	image := imageFixture(600)
	const mib = 1 << 20
	refusal := imageRefusal(1005, "unrecognized schema version")
	short := imageFixture(1)
	cases := map[string]struct {
		schemas []byte
		answers [][]byte
		want    []byte
		failure string
	}{
		"in parts": {[]byte{1}, [][]byte{bytes.Join([][]byte{
			imagePart(len(image), 0, image[:mib]), imagePart(len(image), mib, image[mib:2*mib]), imagePart(len(image), 2*mib, image[2*mib:]),
		}, nil)}, image, ""},
		"one part":                             {[]byte{1}, [][]byte{imagePart(len(short), 0, short)}, short, ""},
		"a member that knows only one message": {[]byte{1, 0}, [][]byte{refusal, imageWhole(2, image, nil)}, image, ""},

		"a refusal":                      {[]byte{1}, [][]byte{imageRefusal(1002, "database does not exist")}, nil, "database does not exist"},
		"a refusal between parts":        {[]byte{1}, [][]byte{append(imagePart(len(image), 0, image[:mib]), imageRefusal(5, "database is being replaced")...)}, nil, "database is being replaced"},
		"an unknown schema after a part": {[]byte{1}, [][]byte{append(imagePart(len(image), 0, image[:mib]), refusal...)}, nil, "unrecognized schema version"},
		"the connection ends":            {[]byte{1}, [][]byte{imagePart(len(image), 0, image[:mib])}, nil, "EOF"},
		"the connection ends in a part":  {[]byte{1}, [][]byte{imagePart(len(image), 0, image[:mib])[:5000]}, nil, "EOF"},
		"a part is missing":              {[]byte{1}, [][]byte{append(imagePart(len(image), 0, image[:mib]), imagePart(len(image), 2*mib, image[2*mib:])...)}, nil, "do not follow"},
		"a part is repeated":             {[]byte{1}, [][]byte{append(imagePart(len(image), 0, image[:mib]), imagePart(len(image), 0, image[:mib])...)}, nil, "do not follow"},
		"the size changes":               {[]byte{1}, [][]byte{append(imagePart(len(image), 0, image[:mib]), imagePart(len(image)+4096, mib, image[mib:])...)}, nil, "do not follow"},
		"more than the size":             {[]byte{1}, [][]byte{imagePart(4096, 0, image[:8192])}, nil, "do not follow"},
		"an empty part":                  {[]byte{1}, [][]byte{imagePart(len(image), 0, nil)}, nil, "no data"},
		"too large":                      {[]byte{1}, [][]byte{imagePart(3<<30+4096, 0, short)}, nil, "3221229568 bytes; at most 3221225472"},
		"not a database":                 {[]byte{1}, [][]byte{imagePart(4096, 0, make([]byte, 4096))}, nil, "not a SQLite database"},
		"another answer":                 {[]byte{1}, [][]byte{imageMessage(9, 2, make([]byte, 24))}, nil, "unsupported"},
		"one message refused":            {[]byte{1, 0}, [][]byte{refusal, refusal}, nil, "unrecognized schema version"},
		"one message with log frames":    {[]byte{1, 0}, [][]byte{refusal, imageWhole(2, short, make([]byte, 32))}, nil, "write-ahead log frames"},
		"one message with another count": {[]byte{1, 0}, [][]byte{refusal, imageWhole(1, short, nil)}, nil, "does not hold"},
		"one message, not a database":    {[]byte{1, 0}, [][]byte{refusal, imageWhole(2, make([]byte, 4096), nil)}, nil, "not a SQLite database"},
		"one message, another name": {[]byte{1, 0}, [][]byte{refusal, bytes.Replace(imageWhole(2, short, nil),
			[]byte("a.db\x00"), []byte("b.db\x00"), 1)}, nil, "unexpected file"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			member := &imageMember{t: t, schemas: c.schemas, answers: c.answers}
			path := filepath.Join(t.TempDir(), "image.db")
			err := ReadDatabaseImage(t.Context(), "node.example:9001", "a.db", member.dial, path)
			if member.dials != len(c.answers) {
				t.Errorf("%d connections, want %d", member.dials, len(c.answers))
			}
			got, readErr := os.ReadFile(path)
			if c.failure != "" {
				if err == nil || !strings.Contains(err.Error(), c.failure) || !os.IsNotExist(readErr) {
					t.Fatalf("err = %v, file %v; want a failure naming %q and no file", err, readErr, c.failure)
				}
				return
			}
			if err != nil || readErr != nil || !bytes.Equal(got, c.want) {
				t.Fatalf("read %d bytes, %v, %v; want the %d bytes of the database", len(got), err, readErr, len(c.want))
			}
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
				t.Fatalf("mode = %v, %v; want 0600", info, err)
			}
		})
	}
}

// A file that is there is neither replaced nor removed.
func TestReadDatabaseImageKeepsAnExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "image.db")
	if err := os.WriteFile(path, []byte("mine"), 0600); err != nil {
		t.Fatal(err)
	}
	member := &imageMember{t: t}
	if err := ReadDatabaseImage(t.Context(), "node.example:9001", "a.db", member.dial, path); !errors.Is(err, os.ErrExist) {
		t.Fatalf("err = %v, want the file to be in the way", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "mine" {
		t.Fatalf("the file holds %q, %v", got, err)
	}
}

// A caller that gives up ends a read from a member that stopped sending.
func TestReadDatabaseImageStopsWithItsContext(t *testing.T) {
	image := imageFixture(600)
	path := filepath.Join(t.TempDir(), "image.db")
	synctest.Test(t, func(t *testing.T) {
		member := &imageMember{t: t, schemas: []byte{1}, answers: [][]byte{imagePart(len(image), 0, image[:1<<20])}, hold: true}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		if err := ReadDatabaseImage(ctx, "node.example:9001", "a.db", member.dial, path); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want the caller's deadline", err)
		}
	})
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("a file was left: %v", err)
	}
}
