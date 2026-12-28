// Package backend keeps each MySQL session on one connection. A connection
// must complete COM_RESET_CONNECTION before it may change owners.
package backend

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/go-hobby/jm/internal/config"
	"github.com/go-mysql-org/go-mysql/client"
	"github.com/go-mysql-org/go-mysql/mysql"

	dsgorm "data-safe/utils/gorm"
)

type Pool struct {
	src    config.Source
	slots  chan struct{}
	mu     sync.Mutex
	mysql  []*client.Conn
	pg     []*PostgresConn
	closed bool
}

func New(src config.Source) *Pool { return &Pool{src: src, slots: make(chan struct{}, src.Max)} }
func (p *Pool) Used() int         { return len(p.slots) }
func (p *Pool) Max() int          { return cap(p.slots) }
func (p *Pool) Acquire(ctx context.Context) (*client.Conn, error) {
	if p.src.Type != "mysql" {
		return nil, errors.New("MySQL connection requested from non-MySQL pool")
	}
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
	if n := len(p.mysql); n > 0 {
		c = p.mysql[n-1]
		p.mysql = p.mysql[:n-1]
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
	var tlsConfig *tls.Config
	if s.TLS || strings.TrimSpace(s.CAPath) != "" {
		configuredTLS, err := sourceTLSConfig(s)
		if err != nil {
			<-p.slots
			return nil, err
		}
		tlsConfig = configuredTLS
	}
	c, err := client.ConnectWithContext(ctx, s.Address, s.Username, s.Password, s.Schema, timeout, func(c *client.Conn) error {
		c.UnsetCapability(mysql.CLIENT_QUERY_ATTRIBUTES | mysql.CLIENT_DEPRECATE_EOF | mysql.CLIENT_MULTI_STATEMENTS)
		_ = c.SetCapability(mysql.CLIENT_MULTI_RESULTS)
		if tlsConfig != nil {
			c.SetTLSConfig(tlsConfig)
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

func sourceTLSConfig(source config.Source) (*tls.Config, error) {
	host, _, err := net.SplitHostPort(source.Address)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(source.CAPath) != "" {
		return dsgorm.BuildMysqlTLSConfig(source.CAPath, host, source.TLSVersion)
	}
	version := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(source.TLSVersion), " ", ""))
	config := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	switch version {
	case "", "default":
	case "tlsv1", "tlsv1.0", "tls1.0", "1.0":
		config.MinVersion, config.MaxVersion = tls.VersionTLS10, tls.VersionTLS10
	case "tlsv1.1", "tls1.1", "1.1":
		config.MinVersion, config.MaxVersion = tls.VersionTLS11, tls.VersionTLS11
	case "tlsv1.2", "tls1.2", "1.2":
		config.MinVersion, config.MaxVersion = tls.VersionTLS12, tls.VersionTLS12
	case "tlsv1.3", "tls1.3", "1.3":
		config.MinVersion, config.MaxVersion = tls.VersionTLS13, tls.VersionTLS13
	default:
		return nil, errors.New("unsupported mysql TLS version " + source.TLSVersion)
	}
	return config, nil
}
func (p *Pool) Release(c *client.Conn, reuse bool) {
	defer func() { <-p.slots }()
	if reuse {
		c.ResetSequence()
		if c.WritePacket([]byte{0, 0, 0, 0, mysql.COM_RESET_CONNECTION}) == nil {
			if _, err := c.ReadOKPacket(); err == nil {
				p.mu.Lock()
				if !p.closed {
					p.mysql = append(p.mysql, c)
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
	for _, c := range p.mysql {
		c.Close()
	}
	p.mysql = nil
	for _, c := range p.pg {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = c.Close(ctx)
		cancel()
	}
	p.pg = nil
}
