package net

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"

	"github.com/ZahakJ/concord/internal/filecrypt"
)

// fileProtocol moves large files (internal/filecrypt) between members: a
// request names a file and what is wanted of it (the manifest, which chunks
// the peer holds, or a run of chunks), and the answer is a sequence of
// length-prefixed frames. Unlike the attachment stream, nothing here is read
// whole: the largest frame is a manifest (2 MiB for the largest file the
// format describes), and a chunk is 1 MiB and 16 bytes. What the frames mean
// is the app's (internal/app/filexfer.go).
const fileProtocol protocol.ID = "/concord/file/1.0.0"

// maxFileRequest bounds the request frame: a small JSON object.
const maxFileRequest = 4 << 10

// MaxFileFrame bounds one answer frame: a manifest at the most.
const MaxFileFrame = filecrypt.MaxManifestSize

// FileFrameGrace is the time a frame may take beyond its size at the
// minimum rate (FileLimits.MinRate when reading, FileServeMinRate when
// serving): room for a slow start, a retransmit, a busy disk. A variable so
// tests can shorten it.
var FileFrameGrace = 30 * time.Second

// FileServeMinRate is the slowest, in bytes a second, a requester may take
// a frame from this device: one that reads slower holds a serving slot for
// nothing, and loses its stream. A variable so tests can change it.
var FileServeMinRate = 32 << 10

// ErrFileTooSlow: a source sent a frame slower than the requester's minimum.
var ErrFileTooSlow = errors.New("net: file source too slow")

// FileLimits bounds one file request's answer.
type FileLimits struct {
	// MaxFrame bounds each frame (MaxFileFrame when 0).
	MaxFrame int
	// MinRate, in bytes a second, is the slowest a frame may arrive once
	// its first byte has (past FileFrameGrace); 0 checks only that the
	// stream keeps moving.
	MinRate int
}

// frameBy is when a frame of n bytes begun now must be through at rate.
func frameBy(n, rate int) time.Time {
	if rate <= 0 {
		return time.Time{}
	}
	return time.Now().Add(FileFrameGrace + time.Duration(n)*time.Second/time.Duration(rate))
}

// FileResponder answers a file request by calling send once per frame. It
// stops when send fails (the requester went away or stopped reading).
type FileResponder func(ctx context.Context, from peer.ID, request []byte, send func(frame []byte) error)

// HandleFiles registers the responder for inbound file requests.
func (n *Host) HandleFiles(responder FileResponder) {
	n.h.SetStreamHandler(fileProtocol, func(s network.Stream) {
		defer s.Close()
		_ = s.SetReadDeadline(time.Now().Add(streamIdle))
		req, err := readFrame(s, maxFileRequest)
		if err != nil {
			_ = s.Reset()
			return
		}
		failed := false
		responder(n.ctx, s.Conn().RemotePeer(), req, func(frame []byte) error {
			if failed {
				return errFileStream
			}
			if err := writeFrameBy(s, frame, MaxFileFrame, frameBy(len(frame), FileServeMinRate)); err != nil {
				failed = true
				return err
			}
			return nil
		})
		if failed {
			_ = s.Reset()
			return
		}
		EndAnswer(s)
	})
}

var errFileStream = errors.New("net: file stream failed")

// RequestFile sends request to an already-connected peer and hands each
// answer frame to each, in order, until the peer ends its answer. The frame
// is only valid during the call. A failing each, or ctx ending, stops the
// transfer at once.
func (n *Host) RequestFile(ctx context.Context, to peer.ID, request []byte, lim FileLimits, each func(frame []byte) error) error {
	if lim.MaxFrame <= 0 {
		lim.MaxFrame = MaxFileFrame
	}
	s, err := n.newStream(ctx, to, fileProtocol)
	if err != nil {
		return fmt.Errorf("net: open file stream: %w", err)
	}
	defer s.Close()
	stop := context.AfterFunc(ctx, func() { _ = s.Reset() })
	defer stop()
	_ = s.SetWriteDeadline(streamDeadline(ctx, streamIdle))
	if err := sendRequest(s, request, maxFileRequest); err != nil {
		return err
	}
	buf := make([]byte, 0, filecrypt.SealedChunkSize)
	// The peer must start answering within the caller's deadline; after
	// that the answer may take as long as it keeps moving.
	deadline := streamDeadline(ctx, streamIdle)
	for {
		frame, err := readFrameInto(s, buf, lim.MaxFrame, deadline, lim.MinRate)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		buf = frame[:0]
		if err := each(frame); err != nil {
			_ = s.Reset()
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		deadline = time.Now().Add(streamIdle)
	}
}

// readFrameInto reads one frame into buf (grown if needed). It returns
// io.EOF only when the stream ends cleanly between frames, and
// ErrFileTooSlow when the frame comes in slower than minRate.
func readFrameInto(s network.Stream, buf []byte, max int, firstByte time.Time, minRate int) ([]byte, error) {
	_ = s.SetReadDeadline(firstByte)
	var hdr [4]byte
	if _, err := io.ReadFull(s, hdr[:]); err != nil {
		if err == io.EOF {
			return nil, io.EOF
		}
		return nil, err
	}
	n := int(binary.BigEndian.Uint32(hdr[:]))
	if n > max {
		return nil, fmt.Errorf("net: frame too large: %d bytes (max %d)", n, max)
	}
	if cap(buf) < n {
		buf = make([]byte, n)
	}
	buf = buf[:n]
	by := frameBy(n, minRate)
	for off := 0; off < n; {
		end := min(off+chunk, n)
		d := time.Now().Add(streamIdle)
		if !by.IsZero() && by.Before(d) {
			d = by
		}
		_ = s.SetReadDeadline(d)
		if _, err := io.ReadFull(s, buf[off:end]); err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			if !by.IsZero() && !time.Now().Before(by) {
				err = ErrFileTooSlow
			}
			return nil, err
		}
		off = end
	}
	return buf, nil
}

// ConnAddrs lists the remote addresses of the open connections to p (which
// transport a transfer rode, for logs and benchmarks).
func (n *Host) ConnAddrs(p peer.ID) []string {
	var out []string
	for _, c := range n.h.Network().ConnsToPeer(p) {
		out = append(out, c.RemoteMultiaddr().String())
	}
	return out
}
