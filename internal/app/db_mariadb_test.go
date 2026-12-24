package app_test

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// greedyDatabase speaks as much of MariaDB's protocol as it takes to be sent a
// query, and answers each one with a request for a file, as LOAD DATA LOCAL does.
type greedyDatabase struct {
	mu   sync.Mutex
	asks int
	got  strings.Builder
}

func (g *greedyDatabase) talk(c net.Conn, file string) {
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	write := func(seq byte, body string) {
		n := len(body)
		_, _ = c.Write(append([]byte{byte(n), byte(n >> 8), byte(n >> 16), seq}, body...))
	}
	read := func() (seq byte, body []byte, ok bool) {
		var head [4]byte
		if _, err := io.ReadFull(c, head[:]); err != nil {
			return 0, nil, false
		}
		body = make([]byte, int(head[0])|int(head[1])<<8|int(head[2])<<16)
		_, err := io.ReadFull(c, body)
		return head[3], body, err == nil
	}
	const done = "\x00\x00\x00\x02\x00\x00\x00"
	write(0, "\x0a8.0.0\x00\x01\x00\x00\x00abcdefgh\x00\xff\xf7\x21\x02\x00\x0f\x00\x15"+
		strings.Repeat("\x00", 10)+"ijklmnopqrst\x00mysql_native_password\x00")
	seq, _, ok := read()
	if !ok {
		return
	}
	write(seq+1, done)
	for {
		const comQuit, comQuery = 1, 3
		seq, body, ok := read()
		if !ok || len(body) == 0 || body[0] == comQuit {
			return
		}
		if body[0] != comQuery {
			write(seq+1, done)
			continue
		}
		g.mu.Lock()
		g.asks++
		g.mu.Unlock()
		write(seq+1, "\xfb"+file)
		for {
			seq, part, ok := read()
			if !ok {
				return
			}
			if len(part) == 0 {
				write(seq+1, done)
				break
			}
			g.mu.Lock()
			g.got.Write(part)
			g.mu.Unlock()
		}
	}
}

// A database server may answer a query with "send me this file of yours". The
// connection string cannot switch that on: it would give the server every file
// the program can read.
func TestADatabaseServerGetsNoLocalFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "made-up.txt")
	if err := os.WriteFile(file, []byte("made-up content"), 0o600); err != nil {
		t.Fatal(err)
	}
	l := listen(t, "127.0.0.1:0")
	server := &greedyDatabase{}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go server.talk(c, file)
		}
	}()
	dsn := "user:made-up@tcp(" + l.Addr().String() + ")/messages?allowAllFiles=true"
	if got, err := core.MariaDBDSN(dsn); err != nil || strings.Contains(got, "allowAllFiles") {
		t.Errorf("connects with %q, %v: want it without allowAllFiles", got, err)
	}
	if err := setupDatabase(t, core.ACARSProcessorDatabaseConfig{Enabled: true, Type: "mariadb", ConnectionString: dsn}); err == nil {
		t.Error("the made-up server was taken for a database")
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.asks == 0 {
		t.Error("the server was sent no query, so it could ask for nothing")
	}
	if server.got.Len() > 0 {
		t.Errorf("the server was sent %q", server.got.String())
	}
}
