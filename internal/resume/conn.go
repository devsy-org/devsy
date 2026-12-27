package resume

import (
	"net"
	"time"
)

type Conn struct {
	*Stream
	local  net.Addr
	remote net.Addr
}

type addr string

func (a addr) Network() string { return "resume" }
func (a addr) String() string  { return string(a) }

func NewConn(stream *Stream, name string) *Conn {
	return &Conn{Stream: stream, local: addr(name), remote: addr("client")}
}

func (c *Conn) LocalAddr() net.Addr                { return c.local }
func (c *Conn) RemoteAddr() net.Addr               { return c.remote }
func (c *Conn) SetDeadline(_ time.Time) error      { return nil }
func (c *Conn) SetReadDeadline(_ time.Time) error  { return nil }
func (c *Conn) SetWriteDeadline(_ time.Time) error { return nil }
