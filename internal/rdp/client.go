// Package rdp is a minimal client for the Firefox Remote Debugging Protocol: JSON packets framed as
// "<length>:<json>" over TCP. See https://firefox-source-docs.mozilla.org/devtools/backend/protocol.html.
package rdp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
)

// maxPacket is the largest packet accepted, to fail cleanly on a corrupt stream.
const maxPacket = 64 << 20

// Message is a decoded packet.
type Message map[string]any

// From returns the actor that sent the message.
func (m Message) From() string {
	s, _ := m["from"].(string)
	return s
}

// String returns a string field, or "".
func (m Message) String(key string) string {
	s, _ := m[key].(string)
	return s
}

// Error is an error reply from an actor.
type Error struct {
	Actor, Name, Message string
}

func (e *Error) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("%s: %s: %s", e.Actor, e.Name, e.Message)
	}
	return fmt.Sprintf("%s: %s", e.Actor, e.Name)
}

// Client is a connection to the Firefox debugger server. It sends one request at a time.
type Client struct {
	conn    net.Conn
	packets chan Message
	done    chan struct{}
	readErr error
	reqMu   sync.Mutex
	// stale counts, per actor, the replies still due to requests that were abandoned, guarded by reqMu.
	stale map[string]int
	// Greeting is the first packet from the root actor.
	Greeting Message
	// Logf, if set, receives debug messages, such as events that are not replies.
	Logf func(format string, args ...any)
}

// Dial connects to the debugger server at addr and waits for its greeting.
func Dial(ctx context.Context, addr string) (*Client, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	return NewClient(ctx, conn)
}

// NewClient wraps an open connection and waits for the greeting from the root actor.
func NewClient(ctx context.Context, conn net.Conn) (*Client, error) {
	c := &Client{conn: conn, packets: make(chan Message, 64), done: make(chan struct{}), stale: map[string]int{}}
	go c.readLoop()
	select {
	case m, ok := <-c.packets:
		if !ok {
			_ = conn.Close()
			return nil, fmt.Errorf("connection closed before the greeting: %w", c.readErr)
		}
		if m.From() != "root" {
			_ = conn.Close()
			return nil, fmt.Errorf("unexpected first packet from %q", m.From())
		}
		c.Greeting = m
		return c, nil
	case <-ctx.Done():
		_ = conn.Close()
		return nil, ctx.Err()
	}
}

func (c *Client) logf(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
	}
}

// Close closes the connection.
func (c *Client) Close() error {
	return c.conn.Close()
}

// Done is closed when the connection is closed.
func (c *Client) Done() <-chan struct{} {
	return c.done
}

func (c *Client) readLoop() {
	defer close(c.done)
	defer close(c.packets)
	r := bufio.NewReader(c.conn)
	for {
		m, err := ReadPacket(r)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				c.readErr = err
			} else {
				c.readErr = io.EOF
			}
			return
		}
		select {
		case c.packets <- m:
		default:
			// Nobody is reading: drop events rather than stall, but keep replies.
			if isEvent(m) {
				continue
			}
			c.packets <- m
		}
	}
}

// ReadPacket reads one "<length>:<json>" packet.
func ReadPacket(r *bufio.Reader) (Message, error) {
	header, err := r.ReadString(':')
	if err != nil {
		if errors.Is(err, io.EOF) && header == "" {
			return nil, io.EOF
		}
		return nil, fmt.Errorf("reading packet header: %w", err)
	}
	n, err := strconv.Atoi(header[:len(header)-1])
	if err != nil || n < 0 || n > maxPacket {
		return nil, fmt.Errorf("invalid packet header %q (bulk packets are not supported)", header)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, fmt.Errorf("reading packet: %w", err)
	}
	var m Message
	if err := json.Unmarshal(buf, &m); err != nil {
		return nil, fmt.Errorf("invalid packet: %w", err)
	}
	return m, nil
}

// WritePacket writes one "<length>:<json>" packet.
func WritePacket(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%d:%s", len(data), data)
	return err
}

// isEvent tells if a packet is a notification rather than a reply. Replies have no "type"; events, such as
// "addonListChanged" or "tabListChanged", do.
func isEvent(m Message) bool {
	_, hasType := m["type"]
	_, hasError := m["error"]
	return hasType && !hasError
}

// Request sends a request of the given type to an actor, with extra fields, and returns its reply.
func (c *Client) Request(ctx context.Context, to, typ string, fields map[string]any) (Message, error) {
	c.reqMu.Lock()
	defer c.reqMu.Unlock()
	req := map[string]any{"to": to, "type": typ}
	for k, v := range fields {
		req[k] = v
	}
	if err := WritePacket(c.conn, req); err != nil {
		return nil, err
	}
	for {
		select {
		case m, ok := <-c.packets:
			if !ok {
				return nil, fmt.Errorf("connection closed while waiting for %s %s: %w", to, typ, c.readErr)
			}
			if isEvent(m) {
				c.logf("ignoring event: %v", m)
				continue
			}
			if n := c.stale[m.From()]; n > 0 {
				// The reply to an earlier, abandoned request: actors answer in order.
				c.stale[m.From()] = n - 1
				c.logf("ignoring late reply: %v", m)
				continue
			}
			if m.From() != to {
				c.logf("ignoring packet: %v", m)
				continue
			}
			if name := m.String("error"); name != "" {
				return nil, &Error{Actor: to, Name: name, Message: m.String("message")}
			}
			return m, nil
		case <-ctx.Done():
			c.stale[to]++
			return nil, ctx.Err()
		}
	}
}

// Addon describes an installed add-on, as returned by the root actor.
type Addon struct {
	ID    string `json:"id"`
	Actor string `json:"actor"`
	Name  string `json:"name"`
}

// AddonsActor returns the actor that installs add-ons.
func (c *Client) AddonsActor(ctx context.Context) (string, error) {
	root, err := c.Request(ctx, "root", "getRoot", nil)
	if err != nil {
		return "", err
	}
	actor := root.String("addonsActor")
	if actor == "" {
		return "", errors.New("this Firefox has no add-ons actor for installing temporary add-ons")
	}
	return actor, nil
}

// InstallTemporaryAddon installs the unpacked extension in dir (an absolute path) as a temporary add-on and
// returns its id.
func (c *Client) InstallTemporaryAddon(ctx context.Context, dir string, openDevTools bool) (string, error) {
	actor, err := c.AddonsActor(ctx)
	if err != nil {
		return "", err
	}
	reply, err := c.Request(ctx, actor, "installTemporaryAddon",
		map[string]any{"addonPath": dir, "openDevTools": openDevTools})
	if err != nil {
		return "", err
	}
	addon, _ := reply["addon"].(map[string]any)
	id, _ := addon["id"].(string)
	if id == "" {
		return "", fmt.Errorf("installTemporaryAddon returned no add-on id: %v", reply)
	}
	return id, nil
}

// ListAddons returns the installed add-ons.
func (c *Client) ListAddons(ctx context.Context) ([]Addon, error) {
	reply, err := c.Request(ctx, "root", "listAddons", nil)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(reply["addons"])
	if err != nil {
		return nil, err
	}
	var addons []Addon
	if err := json.Unmarshal(data, &addons); err != nil {
		return nil, fmt.Errorf("listAddons: %w", err)
	}
	return addons, nil
}

// ReloadAddon reloads the installed add-on with the given id.
func (c *Client) ReloadAddon(ctx context.Context, id string) error {
	addons, err := c.ListAddons(ctx)
	if err != nil {
		return err
	}
	for _, a := range addons {
		if a.ID == id {
			_, err := c.Request(ctx, a.Actor, "reload", nil)
			return err
		}
	}
	return fmt.Errorf("add-on %s is not installed", id)
}
