package rdp_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mikaelstaldal/web-ext-lite/internal/rdp"
	"github.com/mikaelstaldal/web-ext-lite/internal/rdp/rdptest"
)

func TestPacketRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	if err := rdp.WritePacket(&buf, map[string]any{"to": "root", "type": "é"}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(buf.String(), "25:") {
		t.Errorf("length counts bytes, got %q", buf.String())
	}
	m, err := rdp.ReadPacket(bufio.NewReader(&buf))
	if err != nil || m.String("type") != "é" {
		t.Errorf("ReadPacket = %v, %v", m, err)
	}
	for _, bad := range []string{"x:{}", "5:{}", "bulk a b 3:abc", "2:[]"} {
		if _, err := rdp.ReadPacket(bufio.NewReader(strings.NewReader(bad))); err == nil {
			t.Errorf("ReadPacket(%q) succeeded", bad)
		}
	}
}

func dial(t *testing.T, srv *rdptest.Server) *rdp.Client {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go srv.Serve(l)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := rdp.Dial(ctx, l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestInstallAndReload(t *testing.T) {
	srv := &rdptest.Server{AddonID: "a@example.com"}
	c := dial(t, srv)
	ctx := context.Background()
	if c.Greeting.String("applicationType") != "browser" {
		t.Errorf("greeting = %v", c.Greeting)
	}
	id, err := c.InstallTemporaryAddon(ctx, "/x/ext", false)
	if err != nil {
		t.Fatal(err)
	}
	if id != "a@example.com" {
		t.Errorf("id = %q", id)
	}
	if err := c.ReloadAddon(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := c.ReloadAddon(ctx, "missing@example.com"); err == nil {
		t.Error("reloading a missing add-on succeeded")
	}
	if !reflect.DeepEqual(srv.Installed(), []string{"/x/ext"}) || srv.Reloads() != 1 {
		t.Errorf("installed %v, reloads %d", srv.Installed(), srv.Reloads())
	}
}

func TestErrorReply(t *testing.T) {
	c := dial(t, &rdptest.Server{InstallError: "bad manifest"})
	_, err := c.InstallTemporaryAddon(context.Background(), "/x", false)
	var rerr *rdp.Error
	if !errors.As(err, &rerr) || rerr.Message != "bad manifest" {
		t.Fatalf("err = %v", err)
	}
}

func TestClosedConnection(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		_ = rdp.WritePacket(conn, map[string]any{"from": "root"})
		r := bufio.NewReader(conn)
		_, _ = rdp.ReadPacket(r)
		conn.Close()
	}()
	c, err := rdp.Dial(context.Background(), l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Request(context.Background(), "root", "getRoot", nil); err == nil {
		t.Error("request on a closed connection succeeded")
	}
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Error("Done not closed")
	}
}

func TestLateReplyIsNotTakenForTheNext(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	release := make(chan struct{})
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = rdp.WritePacket(conn, map[string]any{"from": "root"})
		r := bufio.NewReader(conn)
		for i := 1; ; i++ {
			if _, err := rdp.ReadPacket(r); err != nil {
				return
			}
			if i == 1 {
				<-release // the first reply comes late
			}
			_ = rdp.WritePacket(conn, map[string]any{"from": "a", "n": i})
		}
	}()
	c, err := rdp.Dial(context.Background(), l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.Request(ctx, "a", "first", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("first: %v", err)
	}
	close(release)
	m, err := c.Request(context.Background(), "a", "second", nil)
	if err != nil {
		t.Fatal(err)
	}
	if m["n"] != 2.0 {
		t.Errorf("second request got reply %v", m)
	}
}
