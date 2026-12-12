// Package rdptest is a fake Firefox debugger server for tests.
package rdptest

import (
	"bufio"
	"net"
	"sync"

	"github.com/mikaelstaldal/web-ext-lite/internal/rdp"
)

// Server answers the requests web-ext-lite makes, like Firefox does.
type Server struct {
	// AddonID is the id given to an installed add-on.
	AddonID string
	// InstallError, if set, is returned by installTemporaryAddon.
	InstallError string

	mu        sync.Mutex
	installed []string
	reloads   int
	requests  []string
}

// Installed returns the paths installed so far.
func (s *Server) Installed() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.installed...)
}

// Reloads returns how many times the add-on was reloaded.
func (s *Server) Reloads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reloads
}

// Requests returns the "to type" of every request received.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// Serve accepts connections on l until it is closed.
func (s *Server) Serve(l net.Listener) {
	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		go s.handle(conn)
	}
}

func (s *Server) handle(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	w := func(v any) bool { return rdp.WritePacket(conn, v) == nil }
	if !w(map[string]any{"from": "root", "applicationType": "browser", "traits": map[string]any{}}) {
		return
	}
	r := bufio.NewReader(conn)
	for {
		req, err := rdp.ReadPacket(r)
		if err != nil {
			return
		}
		to, typ := req.String("to"), req.String("type")
		s.mu.Lock()
		s.requests = append(s.requests, to+" "+typ)
		s.mu.Unlock()
		var reply map[string]any
		switch to + " " + typ {
		case "root getRoot":
			reply = map[string]any{"from": "root", "addonsActor": "server1.addons"}
		case "server1.addons installTemporaryAddon":
			if s.InstallError != "" {
				reply = map[string]any{"from": to, "error": "installTemporaryAddonError", "message": s.InstallError}
				break
			}
			s.mu.Lock()
			s.installed = append(s.installed, req.String("addonPath"))
			s.mu.Unlock()
			// Firefox sends events too; the client must skip them.
			w(map[string]any{"from": "root", "type": "addonListChanged"})
			reply = map[string]any{"from": to, "addon": map[string]any{"id": s.AddonID, "actor": false}}
		case "root listAddons":
			w(map[string]any{"from": "root", "type": "addonListChanged"})
			reply = map[string]any{"from": "root", "addons": []any{
				map[string]any{"id": "other@example.com", "actor": "server1.addon1"},
				map[string]any{"id": s.AddonID, "actor": "server1.addon2"},
			}}
		case "server1.addon2 reload":
			s.mu.Lock()
			s.reloads++
			s.mu.Unlock()
			reply = map[string]any{"from": to}
		default:
			reply = map[string]any{"from": to, "error": "unrecognizedPacketType", "message": typ}
		}
		if !w(reply) {
			return
		}
	}
}
