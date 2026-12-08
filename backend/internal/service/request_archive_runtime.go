package service

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/klauspost/compress/zstd"
)

// Fork-only (LichKing-2234/sub2api): how the request archive is attached without
// touching upstream wiring. The service hangs off the BackupService (which already
// owns the settings repository, the secret encryptor and the backup S3 settings it
// reuses), the S3 store factory registers itself from the repository package, and
// shutdown is detected from the process signals. No wire provider, no constructor
// change, no cleanup-list entry: nothing in the generated wiring changes.

var (
	errRequestArchiveNoFactory = errors.New("request archive S3 store factory is not registered")

	requestArchiveStoreFactoryMu sync.RWMutex
	requestArchiveStoreFactory   RequestArchiveStoreFactory

	requestArchiveOnce     sync.Once
	requestArchiveInstance *RequestArchiveService
)

// RegisterRequestArchiveStoreFactory is called from the repository package's init.
func RegisterRequestArchiveStoreFactory(factory RequestArchiveStoreFactory) {
	requestArchiveStoreFactoryMu.Lock()
	requestArchiveStoreFactory = factory
	requestArchiveStoreFactoryMu.Unlock()
}

func registeredRequestArchiveStoreFactory() RequestArchiveStoreFactory {
	requestArchiveStoreFactoryMu.RLock()
	defer requestArchiveStoreFactoryMu.RUnlock()
	return requestArchiveStoreFactory
}

// RequestArchive returns the process-wide request archive, starting it on first use.
func (s *BackupService) RequestArchive() *RequestArchiveService {
	if s == nil {
		return nil
	}
	requestArchiveOnce.Do(func() {
		svc := NewRequestArchiveService(s.settingRepo, s.encryptor, s, func(ctx context.Context, cfg *BackupS3Config) (RequestArchiveObjectStore, error) {
			factory := registeredRequestArchiveStoreFactory()
			if factory == nil {
				return nil, errRequestArchiveNoFactory
			}
			return factory(ctx, cfg)
		})
		svc.Start()
		svc.drainOnShutdownSignal(s)
		requestArchiveInstance = svc
	})
	return requestArchiveInstance
}

// requestArchiveDrainDelay lets in-flight requests finish (the HTTP server allows
// them 5 s on shutdown) before the final flush.
const requestArchiveDrainDelay = 4 * time.Second

// drainOnShutdownSignal uploads what is queued once the process receives
// SIGTERM/SIGINT. It holds the backup service's WaitGroup, which the existing
// shutdown cleanup (BackupService.Stop) already waits on, so the process does not
// exit before the final upload. Bounded by requestArchiveDrainDelay plus
// requestArchiveStopTimeout, well inside the cleanup's 10 s budget after the
// server's 5 s shutdown.
func (s *RequestArchiveService) drainOnShutdownSignal(backup *BackupService) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		defer signal.Stop(ch)
		select {
		case <-ch:
		case <-s.stopCh:
			return
		}
		if backup != nil {
			backup.wg.Add(1)
			defer backup.wg.Done()
		}
		s.draining.Store(true) // encoders flush every second from now on
		time.Sleep(requestArchiveDrainDelay)
		s.Stop()
	}()
}

func (s *RequestArchiveService) reserve(n int64) bool {
	if n <= 0 {
		return true
	}
	if s.budget.Add(n) > requestArchiveBudgetBytes {
		s.budget.Add(-n)
		return false
	}
	return true
}

// RequestArchiveCapture keeps a copy of a request body while the gateway reads it,
// so the archive sees the bytes exactly as the client sent them.
type RequestArchiveCapture struct {
	svc      *RequestArchiveService
	src      io.ReadCloser
	length   int64 // announced Content-Length, -1 if unknown
	buf      []byte
	reserved int64
	skipped  string // why the body will not be kept ("" = keeping it)
	eof      bool
}

// CaptureBody wraps a request body. It returns nil (leave the body alone) when
// archiving is off or the byte budget cannot hold the announced length.
func (s *RequestArchiveService) CaptureBody(body io.ReadCloser, contentLength int64) *RequestArchiveCapture {
	if !s.Active() || body == nil || body == http.NoBody {
		return nil
	}
	c := &RequestArchiveCapture{svc: s, src: body, length: contentLength}
	switch {
	case contentLength > requestArchiveMaxBodyBytes:
		c.skipped = "too_large"
	case contentLength > 0:
		if !s.reserve(contentLength) {
			s.stats.droppedBudget.Add(1)
			return nil
		}
		c.reserved = contentLength
		c.buf = make([]byte, 0, contentLength)
	}
	return c
}

func (c *RequestArchiveCapture) Read(p []byte) (int, error) {
	n, err := c.src.Read(p)
	if n > 0 && c.skipped == "" {
		c.keep(p[:n])
	}
	if err == io.EOF {
		c.eof = true
	}
	return n, err
}

func (c *RequestArchiveCapture) Close() error { return c.src.Close() }

func (c *RequestArchiveCapture) keep(p []byte) {
	need := int64(len(c.buf) + len(p))
	if need > requestArchiveMaxBodyBytes {
		c.skip("too_large")
		return
	}
	if need > c.reserved {
		grow := need - c.reserved
		if grow < 1<<20 {
			grow = 1 << 20
		}
		if !c.svc.reserve(grow) {
			c.svc.stats.droppedBudget.Add(1)
			c.skip("budget")
			return
		}
		c.reserved += grow
	}
	c.buf = append(c.buf, p...)
}

func (c *RequestArchiveCapture) skip(reason string) {
	c.skipped = reason
	c.buf = nil
	c.release()
}

func (c *RequestArchiveCapture) release() {
	if c.reserved > 0 {
		c.svc.budget.Add(-c.reserved)
		c.reserved = 0
	}
}

// Discard drops the captured bytes (the request is not archived).
func (c *RequestArchiveCapture) Discard() {
	if c != nil {
		c.buf = nil
		c.release()
	}
}

// Record hands the captured body (and its budget reservation) to a new record.
func (c *RequestArchiveCapture) Record(started time.Time) *RequestArchiveRecord {
	rec := &RequestArchiveRecord{
		Version: requestArchiveRecordVersion,
		Time:    started.UTC(),
		Host:    c.svc.host,
	}
	complete := c.eof || (c.length >= 0 && int64(len(c.buf)) == c.length)
	switch {
	case c.skipped != "":
		rec.BodyOmitted = c.skipped
		if c.length > 0 {
			rec.BodyBytes = int(c.length)
		}
	case !complete:
		rec.BodyOmitted = "not_read"
		rec.BodyBytes = len(c.buf)
		c.Discard()
	default:
		rec.body, rec.reserved = c.buf, c.reserved
		rec.BodyBytes = len(c.buf)
		c.buf, c.reserved = nil, 0
	}
	c.release()
	return rec
}

// decodeRequestArchiveBody undoes the client's Content-Encoding: the capture sees
// the bytes before the gateway decodes them. ok=false keeps the raw bytes.
func decodeRequestArchiveBody(body []byte, encoding string) ([]byte, bool) {
	const limit = 2 * requestArchiveMaxBodyBytes
	var r io.Reader
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "identity":
		return body, true
	case "zstd":
		dec, err := zstd.NewReader(bytes.NewReader(body), zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(limit))
		if err != nil {
			return body, false
		}
		defer dec.Close()
		r = dec
	case "gzip", "x-gzip":
		gz, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return body, false
		}
		r = gz
	case "deflate":
		if zr, err := zlib.NewReader(bytes.NewReader(body)); err == nil {
			r = zr
		} else {
			r = flate.NewReader(bytes.NewReader(body))
		}
	default:
		return body, false
	}
	out, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || len(out) > limit {
		return body, false
	}
	return out, true
}
