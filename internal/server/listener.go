// Package server accepts device connections and turns frames into stored positions.
package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/karim/tracker/internal/protocol"
	"github.com/karim/tracker/internal/store"
)

type Counters struct {
	Connections  atomic.Int64
	Accepted     atomic.Int64
	Rejected     atomic.Int64
	BytesIn      atomic.Int64
	LoginFailed  atomic.Int64
	OpenSessions atomic.Int64
}

type Server struct {
	Addr        string
	Registry    *protocol.Registry
	Store       store.Store
	Log         *slog.Logger
	ReadTimeout time.Duration
	Counters    Counters

	mu    sync.Mutex
	ln    net.Listener
	conns map[net.Conn]struct{}
}

func New(addr string, reg *protocol.Registry, st store.Store, log *slog.Logger) *Server {
	return &Server{
		Addr:        addr,
		Registry:    reg,
		Store:       st,
		Log:         log,
		ReadTimeout: 90 * time.Second,
		conns:       map[net.Conn]struct{}{},
	}
}

// Listen binds the port. Separated from Serve so tests can bind :0 and know the address.
func (s *Server) Listen() error {
	ln, err := net.Listen("tcp", s.Addr)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.ln = ln
	s.mu.Unlock()
	return nil
}

func (s *Server) AddrString() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return s.Addr
	}
	return s.ln.Addr().String()
}

// Serve accepts until the context is cancelled, then closes every open connection.
func (s *Server) Serve(ctx context.Context) error {
	s.mu.Lock()
	ln := s.ln
	s.mu.Unlock()
	if ln == nil {
		return errors.New("server: Listen was not called")
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
		s.mu.Lock()
		for c := range s.conns {
			_ = c.Close()
		}
		s.mu.Unlock()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return nil
			default:
			}
			return err
		}
		s.Counters.Connections.Add(1)
		s.track(conn, true)
		go s.handle(ctx, conn)
	}
}

func (s *Server) track(c net.Conn, add bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if add {
		s.conns[c] = struct{}{}
	} else {
		delete(s.conns, c)
	}
}

func (s *Server) handle(ctx context.Context, conn net.Conn) {
	defer func() {
		if r := recover(); r != nil {
			s.Log.Error("panic in session", "err", r)
		}
		_ = conn.Close()
		s.track(conn, false)
	}()

	remote := conn.RemoteAddr().String()
	dec := protocol.NewStreamDecoder(conn)
	var device protocol.Device
	authed := false

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		_ = conn.SetReadDeadline(time.Now().Add(s.ReadTimeout))
		frame, err := dec.Next()
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return
			}
			if errors.Is(err, protocol.ErrBadCRC) {
				s.Counters.Rejected.Add(1)
				s.Log.Warn("bad crc, frame dropped without ack", "remote", remote, "device", device.IMEI)
				_ = s.Store.SaveEvent(ctx, store.Event{At: time.Now().UTC(), Kind: "crc_reject", Device: device.IMEI, Detail: remote})
				continue
			}
			// Framing is unrecoverable: the stream is no longer trustworthy.
			s.Counters.Rejected.Add(1)
			s.Log.Warn("closing connection", "remote", remote, "err", err)
			_ = s.Store.SaveEvent(ctx, store.Event{At: time.Now().UTC(), Kind: "close", Device: device.IMEI, Detail: err.Error()})
			return
		}

		switch frame.Protocol {
		case protocol.ProtoLogin:
			imei, err := protocol.DecodeLogin(frame)
			if err != nil {
				s.Counters.Rejected.Add(1)
				return
			}
			d, ok := s.Registry.Get(imei)
			if !ok {
				s.Counters.LoginFailed.Add(1)
				s.Counters.Rejected.Add(1)
				s.Log.Warn("unknown imei refused", "imei", imei, "remote", remote)
				_ = s.Store.SaveEvent(ctx, store.Event{At: time.Now().UTC(), Kind: "login_refused", Device: imei, Detail: remote})
				return // no ack: the device must not believe it is registered
			}
			device, authed = d, true
			s.Counters.OpenSessions.Add(1)
			s.Log.Info("device logged in", "imei", imei, "plate", d.Plate, "remote", remote)
			_ = s.Store.SaveEvent(ctx, store.Event{At: time.Now().UTC(), Kind: "login", Device: imei, Detail: remote})
			if _, err := conn.Write(protocol.ACK(protocol.ProtoLogin, frame.Serial)); err != nil {
				return
			}

		case protocol.ProtoLocation:
			if !authed {
				s.Counters.Rejected.Add(1)
				return // a position before a login is not a device we know
			}
			pos, err := protocol.DecodePosition(frame)
			if err != nil {
				s.Counters.Rejected.Add(1)
				continue
			}
			pos.DeviceID = device.IMEI
			if !pos.Valid {
				s.Counters.Rejected.Add(1)
				continue
			}
			if err := s.Store.SavePosition(ctx, *pos, device); err != nil {
				s.Log.Error("store failed", "err", err)
				continue
			}
			s.Counters.Accepted.Add(1)
			if _, err := conn.Write(protocol.ACK(protocol.ProtoLocation, frame.Serial)); err != nil {
				return
			}

		case protocol.ProtoStatus:
			if !authed {
				s.Counters.Rejected.Add(1)
				return
			}
			s.Counters.Accepted.Add(1)
			if _, err := conn.Write(protocol.ACK(protocol.ProtoStatus, frame.Serial)); err != nil {
				return
			}

		default:
			s.Counters.Rejected.Add(1)
			s.Log.Warn("unsupported protocol number", "proto", frame.Protocol, "device", device.IMEI)
		}
	}
}
