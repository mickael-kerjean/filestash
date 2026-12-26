package plg_backend_samba

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hirochachacha/go-smb2/v2"
)

const (
	readaheadChunk    = 1024 * 1024
	readaheadInflight = 8
)

type smbFile interface {
	ReadAt(context.Context, []byte, int64) (int, error)
	Seek(context.Context, int64, int) (int64, error)
	Close(context.Context) error
}

type readahead struct {
	f          smbFile
	inflight   *atomic.Int32
	queue      []chan chunk
	cur        chunk
	ctx        context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	wg         sync.WaitGroup
	closeOnce  sync.Once
	closeErr   error
	closed     bool
	started    bool
	nextOffset int64
}

type chunk struct {
	data []byte
	err  error
}

func NewReadahead(ctx context.Context, f *smb2.File, inflight *atomic.Int32) io.ReadCloser {
	return newReadahead(ctx, f, inflight)
}

// newReadahead keeps the SMB file behind a small interface so the read/close
// lifecycle can be tested without a running SMB server.
func newReadahead(ctx context.Context, f smbFile, inflight *atomic.Int32) io.ReadCloser {
	readCtx, cancel := context.WithCancel(ctx)
	inflight.Add(1)
	return &readahead{ctx: readCtx, cancel: cancel, f: f, inflight: inflight}
}

func (this *readahead) Seek(offset int64, whence int) (int64, error) {
	this.mu.Lock()
	defer this.mu.Unlock()
	if this.closed {
		return 0, io.ErrClosedPipe
	}
	if this.started {
		return 0, errors.New("seek not supported after read")
	}
	ret, err := this.f.Seek(this.ctx, offset, whence)
	if err == nil {
		this.nextOffset = ret
	}
	return ret, err
}

func (this *readahead) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	this.mu.Lock()
	defer this.mu.Unlock()
	if this.closed {
		return 0, io.ErrClosedPipe
	}
	for len(this.cur.data) == 0 {
		if this.cur.err != nil {
			return 0, this.cur.err
		}
		for len(this.queue) < readaheadInflight {
			this.request()
		}
		this.cur = <-this.queue[0]
		this.queue = this.queue[1:]
	}
	n := copy(p, this.cur.data)
	this.cur.data = this.cur.data[n:]
	return n, nil
}

func (this *readahead) Close() error {
	this.closeOnce.Do(func() {
		// Unblock an in-flight Read before waiting for its mutex. ReadAt uses
		// this derived context, so cancellation terminates the network request.
		this.cancel()
		this.mu.Lock()
		defer this.mu.Unlock()
		this.closed = true
		// ReadAt calls are independent and buffered channels let them finish
		// without a receiver. Wait before closing the SMB file or releasing the
		// backend's inflight slot.
		this.wg.Wait()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(this.ctx), 5*time.Second)
		defer cancel()
		this.closeErr = this.f.Close(ctx)
		this.inflight.Add(-1)
	})
	return this.closeErr
}

func (this *readahead) request() {
	c := make(chan chunk, 1)
	this.queue = append(this.queue, c)
	offset := this.nextOffset
	this.nextOffset += readaheadChunk
	this.started = true
	this.wg.Add(1)
	go func() {
		defer this.wg.Done()
		buf := make([]byte, readaheadChunk)
		n, err := this.f.ReadAt(this.ctx, buf, offset)
		c <- chunk{buf[:n], err}
	}()
}
