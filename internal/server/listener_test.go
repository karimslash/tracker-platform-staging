package server

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/karim/tracker/internal/protocol"
	"github.com/karim/tracker/internal/store"
)

func newTestServer(t *testing.T) (*Server, *store.Memory, string) {
	t.Helper()
	reg := protocol.NewRegistry()
	reg.Add(protocol.Device{IMEI: "869999000000101", Plate: "TEST-1", Model: "GT06N"})
	mem := &store.Memory{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := New("127.0.0.1:0", reg, mem, log)
	if err := srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = srv.Serve(ctx) }()
	t.Cleanup(cancel)
	return srv, mem, srv.AddrString()
}

func readACK(t *testing.T, conn net.Conn) []byte {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	ack := make([]byte, 10)
	if _, err := io.ReadFull(conn, ack); err != nil {
		t.Fatalf("reading ack: %v", err)
	}
	return ack
}

func TestLoginAndFiftyPositions(t *testing.T) {
	_, mem, addr := newTestServer(t)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	login, _ := protocol.EncodeLogin("869999000000101", 1)
	if _, err := conn.Write(login); err != nil {
		t.Fatal(err)
	}
	if ack := readACK(t, conn); ack[3] != protocol.ProtoLogin {
		t.Fatalf("login ack protocol = 0x%02X", ack[3])
	}

	for i := 0; i < 50; i++ {
		f := protocol.EncodePosition(uint16(i+2), 26.42+float64(i)*0.0001, 50.10, 40, 90, 9, true, time.Now().Unix())
		if _, err := conn.Write(f); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		if ack := readACK(t, conn); ack[3] != protocol.ProtoLocation {
			t.Fatalf("position ack %d protocol = 0x%02X", i, ack[3])
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if pos, _ := mem.Counts(); pos == 50 {
			return
		}
		if time.Now().After(deadline) {
			pos, _ := mem.Counts()
			t.Fatalf("stored %d positions, want 50", pos)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestUnknownIMEIIsRefusedWithoutACK(t *testing.T) {
	srv, mem, addr := newTestServer(t)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	login, _ := protocol.EncodeLogin("869999000000999", 1)
	if _, err := conn.Write(login); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 10)
	if n, err := conn.Read(buf); err == nil && n > 0 {
		t.Fatalf("server answered an unknown imei with % x", buf[:n])
	}
	if got := srv.Counters.LoginFailed.Load(); got != 1 {
		t.Fatalf("login_failed = %d, want 1", got)
	}
	if pos, _ := mem.Counts(); pos != 0 {
		t.Fatalf("stored %d positions for an unknown device", pos)
	}
}

func TestBadCRCDroppedWithoutStoring(t *testing.T) {
	srv, mem, addr := newTestServer(t)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	login, _ := protocol.EncodeLogin("869999000000101", 1)
	_, _ = conn.Write(login)
	_ = readACK(t, conn)

	bad := protocol.EncodePosition(2, 26.42, 50.10, 40, 90, 9, true, time.Now().Unix())
	bad[len(bad)-3] ^= 0xFF
	_, _ = conn.Write(bad)

	_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	buf := make([]byte, 10)
	if n, err := conn.Read(buf); err == nil && n > 0 {
		t.Fatalf("server acked a corrupt frame: % x", buf[:n])
	}
	time.Sleep(100 * time.Millisecond)
	if pos, _ := mem.Counts(); pos != 0 {
		t.Fatalf("corrupt frame was stored (%d positions)", pos)
	}
	if got := srv.Counters.Rejected.Load(); got == 0 {
		t.Fatal("rejected counter did not move")
	}

	good := protocol.EncodePosition(3, 26.43, 50.11, 41, 91, 9, true, time.Now().Unix())
	_, _ = conn.Write(good)
	if ack := readACK(t, conn); ack[3] != protocol.ProtoLocation {
		t.Fatal("good frame after a bad one was not acked")
	}
}

func TestPositionBeforeLoginClosesConnection(t *testing.T) {
	_, mem, addr := newTestServer(t)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	f := protocol.EncodePosition(2, 26.42, 50.10, 40, 90, 9, true, time.Now().Unix())
	_, _ = conn.Write(f)
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 10)
	if n, err := conn.Read(buf); err == nil && n > 0 {
		t.Fatalf("position before login was answered: % x", buf[:n])
	}
	time.Sleep(100 * time.Millisecond)
	if pos, _ := mem.Counts(); pos != 0 {
		t.Fatal("position before login was stored")
	}
}

func TestFrameSplitAcrossTCPWrites(t *testing.T) {
	_, mem, addr := newTestServer(t)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	login, _ := protocol.EncodeLogin("869999000000101", 1)
	_, _ = conn.Write(login)
	_ = readACK(t, conn)

	f := protocol.EncodePosition(9, 26.42, 50.10, 40, 90, 9, true, time.Now().Unix())
	for _, chunk := range [][]byte{f[:3], f[3:11], f[11:]} {
		if _, err := conn.Write(chunk); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if ack := readACK(t, conn); ack[3] != protocol.ProtoLocation {
		t.Fatal("split frame was not acked")
	}
	deadline := time.Now().Add(time.Second)
	for {
		if pos, _ := mem.Counts(); pos == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("split frame was not stored")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
