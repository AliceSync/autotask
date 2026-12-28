package run

import (
	"context"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"
)

// DownloadPool is shared by downloads and version archives. A permit covers
// a request until its response body closes. Waiters enter in FIFO order.
type DownloadPool struct {
	mu          sync.Mutex
	limit, used int
	queue       []chan struct{}
}

func NewDownloadPool(n int) *DownloadPool { return &DownloadPool{limit: n} }
func (p *DownloadPool) Resize(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.limit = n
	p.grant()
}
func (p *DownloadPool) Used() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.used
}
func (p *DownloadPool) grant() {
	for p.used < p.limit && len(p.queue) > 0 {
		ch := p.queue[0]
		p.queue[0] = nil
		p.queue = p.queue[1:]
		p.used++
		close(ch)
	}
}
func (p *DownloadPool) release() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.used--
	p.grant()
}
func (p *DownloadPool) acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	ch := make(chan struct{})
	p.queue = append(p.queue, ch)
	p.grant()
	p.mu.Unlock()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		p.mu.Lock()
		defer p.mu.Unlock()
		if i := slices.Index(p.queue, ch); i >= 0 {
			p.queue = slices.Delete(p.queue, i, i+1)
		} else {
			// Cancellation raced a grant. Hand the unused slot back.
			p.used--
			p.grant()
		}
		return ctx.Err()
	}
}

type downloadTransport struct {
	base http.RoundTripper
	pool *DownloadPool
}

func (tr downloadTransport) RoundTrip(req *http.Request) (resp *http.Response, err error) {
	if tr.pool != nil {
		if err = tr.pool.acquire(req.Context()); err != nil {
			if req.Body != nil {
				req.Body.Close()
			}
			return nil, err
		}
	}
	progress := info(req.Context())
	progress.connections(1)
	release := func() {
		progress.connections(-1)
		if tr.pool != nil {
			tr.pool.release()
		}
	}
	handedOff := false
	defer func() {
		if !handedOff {
			release()
		}
	}()
	resp, err = tr.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = &slotBody{ReadCloser: resp.Body, release: release}
	handedOff = true
	return resp, nil
}
func (tr downloadTransport) CloseIdleConnections() {
	if c, ok := tr.base.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

type slotBody struct {
	io.ReadCloser
	once    sync.Once
	release func()
}

func (b *slotBody) Close() (err error) {
	b.once.Do(func() { defer b.release(); err = b.ReadCloser.Close() })
	return
}

// Transfer is a point-in-time copy. Active records are read from memory,
// so a large transfer never causes a stream of progress writes to the journal.
type Transfer struct {
	Mode              string  `json:"mode"`
	Received          int64   `json:"received"`
	Total             int64   `json:"total"`
	Parts             int     `json:"parts"`
	Completed         int     `json:"completed"`
	Active            int     `json:"active"`
	Peak              int     `json:"peak"`
	Requests          int     `json:"requests"`
	RequestsPerSecond float64 `json:"requestsPerSecond,omitempty"`
	Retries           int     `json:"retries"`
	Reused            int     `json:"reused,omitempty"`
	Fallback          string  `json:"fallback,omitempty"`
}

type Progress struct {
	mu          sync.Mutex
	data        Transfer
	first, last time.Time
}
type progressKey struct{}

func WithProgress(ctx context.Context, p *Progress) context.Context {
	return context.WithValue(ctx, progressKey{}, p)
}
func info(ctx context.Context) *Progress {
	p, _ := ctx.Value(progressKey{}).(*Progress)
	return p
}
func (p *Progress) Snapshot() *Transfer {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.data.Mode == "" {
		return nil
	}
	d := p.data
	// Freeze the window at the last response close. Hashing, publication
	// and delivery of notifications are not part of the request rate.
	end := p.last
	if d.Active > 0 {
		end = time.Now()
	}
	if elapsed := end.Sub(p.first); d.Requests > 0 && elapsed >= time.Second {
		d.RequestsPerSecond = float64(d.Requests) / elapsed.Seconds()
	}
	return &d
}
func (p *Progress) Reset() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.data = Transfer{}
	p.first, p.last = time.Time{}, time.Time{}
	p.mu.Unlock()
}
func (p *Progress) start(mode string, total int64, parts int, fallback string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.data.Mode, p.data.Total, p.data.Parts, p.data.Fallback = mode, max(0, total), parts, fallback
}
func (p *Progress) connections(n int) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if n > 0 {
		if p.data.Requests == 0 {
			p.first = time.Now()
			if p.data.Mode == "" {
				p.data.Mode = "request"
			}
		}
		p.data.Requests += n
	}
	p.data.Active += n
	if p.data.Active == 0 {
		p.last = time.Now()
	}
	p.data.Peak = max(p.data.Peak, p.data.Active)
}
func (p *Progress) count(bytes int64, completed, retries int) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.data.Received += bytes
	p.data.Completed += completed
	p.data.Retries += retries
}

func (p *Progress) reused(n int64) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.data.Reused++
	p.data.Received += n
	p.data.Completed++
}

type countedWriter struct {
	dest     io.Writer
	progress *Progress
}

func (w countedWriter) Write(b []byte) (int, error) {
	n, err := w.dest.Write(b)
	w.progress.count(int64(n), 0, 0)
	return n, err
}
