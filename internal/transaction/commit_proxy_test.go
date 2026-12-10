package transaction

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestCommitAcknowledgementLossReturnsUnknownWithoutRetry(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	directConfig, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	directPool, err := pgxpool.NewWithConfig(ctx, directConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(directPool.Close)
	if err = directPool.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	table := "rsq_commit_unknown_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = directPool.Exec(ctx, `CREATE TABLE `+table+` (id bigserial PRIMARY KEY, value text NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = directPool.Exec(context.Background(), `DROP TABLE IF EXISTS `+table) })

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var dropped atomic.Bool
	var connections sync.WaitGroup
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			client, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			connections.Add(1)
			go func() {
				defer connections.Done()
				proxyPostgresConnection(client, net.JoinHostPort(directConfig.ConnConfig.Host, strconv.Itoa(int(directConfig.ConnConfig.Port))), &dropped)
			}()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-acceptDone
		connections.Wait()
	})

	proxyConfig, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	proxyConfig.ConnConfig.Host = "127.0.0.1"
	proxyConfig.ConnConfig.Port = uint16(listener.Addr().(*net.TCPAddr).Port)
	proxyConfig.ConnConfig.TLSConfig = nil
	proxyConfig.ConnConfig.Fallbacks = nil
	proxyConfig.MaxConns = 1
	proxyPool, err := pgxpool.NewWithConfig(ctx, proxyConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(proxyPool.Close)
	if err = proxyPool.Ping(ctx); err != nil {
		t.Fatal(err)
	}

	_, err = Execute(ctx, proxyPool, Options{Retries: 3}, `INSERT INTO `+table+`(value) VALUES ('committed') RETURNING id`, nil, "scalar")
	if !errors.Is(err, ErrCommitUnknown) {
		t.Fatalf("execute error=%v want ErrCommitUnknown", err)
	}
	if !dropped.Load() {
		t.Fatal("proxy did not drop the COMMIT acknowledgement")
	}
	var count int
	if err = directPool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("transaction executed %d times after acknowledgement loss, want exactly once", count)
	}
}

func proxyPostgresConnection(client net.Conn, upstream string, dropped *atomic.Bool) {
	defer client.Close()
	server, err := net.DialTimeout("tcp", upstream, 5*time.Second)
	if err != nil {
		return
	}
	defer server.Close()
	go func() { _, _ = io.Copy(server, client) }()
	for {
		var header [5]byte
		if _, err = io.ReadFull(server, header[:]); err != nil {
			return
		}
		length := int(binary.BigEndian.Uint32(header[1:]))
		if length < 4 || length > 64*1024*1024 {
			return
		}
		payload := make([]byte, length-4)
		if _, err = io.ReadFull(server, payload); err != nil {
			return
		}
		if header[0] == 'C' && bytes.Equal(payload, []byte("COMMIT\x00")) && dropped.CompareAndSwap(false, true) {
			return
		}
		packet := append(header[:], payload...)
		if _, err = io.Copy(client, bytes.NewReader(packet)); err != nil {
			return
		}
	}
}
