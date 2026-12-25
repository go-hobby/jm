// Package backend keeps each MySQL session on one connection. A connection
// must complete COM_RESET_CONNECTION before it may change owners.
package backend

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/go-hobby/jm/internal/config"
	"github.com/go-mysql-org/go-mysql/client"
	"github.com/go-mysql-org/go-mysql/mysql"
)

type Pool struct {
	src    config.Source
	slots  chan struct{}
	mu     sync.Mutex
	idle   []*client.Conn
	closed bool
}

func New(src config.Source) *Pool { return &Pool{src: src, slots: make(chan struct{}, src.Max)} }
func (p *Pool) Used() int         { return len(p.slots) }
func (p *Pool) Acquire(ctx context.Context) (*client.Conn, error) {
	s := p.src
	timeout := time.Duration(s.Timeout) * time.Millisecond
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case p.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		<-p.slots
		return nil, errors.New("pool closed")
	}
	var c *client.Conn
	if n := len(p.idle); n > 0 {
		c = p.idle[n-1]
		p.idle = p.idle[:n-1]
	}
	p.mu.Unlock()
	if c != nil {
		c.SetDeadline(time.Now().Add(timeout))
		if c.Ping() == nil {
			c.SetDeadline(time.Time{})
			return c, nil
		}
		c.Close()
	}
	c, err := client.ConnectWithContext(ctx, s.Address, s.Username, s.Password, s.Schema, timeout, func(c *client.Conn) error {
		c.UnsetCapability(mysql.CLIENT_QUERY_ATTRIBUTES | mysql.CLIENT_DEPRECATE_EOF | mysql.CLIENT_MULTI_STATEMENTS | mysql.CLIENT_MULTI_RESULTS)
		if s.TLS {
			host, _, _ := net.SplitHostPort(s.Address)
			c.SetTLSConfig(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		}
		c.ReadTimeout = 30 * time.Second
		c.WriteTimeout = 30 * time.Second
		return nil
	})
	if err != nil {
		<-p.slots
		return nil, err
	}
	return c, nil
}
func (p *Pool) Release(c *client.Conn, reuse bool) {
	defer func() { <-p.slots }()
	if reuse {
		c.ResetSequence()
		if c.WritePacket([]byte{0, 0, 0, 0, mysql.COM_RESET_CONNECTION}) == nil {
			if _, err := c.ReadOKPacket(); err == nil {
				p.mu.Lock()
				if !p.closed {
					p.idle = append(p.idle, c)
					p.mu.Unlock()
					return
				}
				p.mu.Unlock()
			}
		}
	}
	c.Close()
}
func (p *Pool) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for _, c := range p.idle {
		c.Close()
	}
	p.idle = nil
}
