package plg_backend_samba

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type mockSMBFile struct {
	mu       sync.Mutex
	reads    int
	seeks    int
	closes   int
	offsets  []int64
	closeErr error
	block    bool
}

func (m *mockSMBFile) ReadAt(ctx context.Context, p []byte, offset int64) (int, error) {
	m.mu.Lock()
	m.reads++
	m.offsets = append(m.offsets, offset)
	m.mu.Unlock()
	if m.block {
		<-ctx.Done()
		return 0, ctx.Err()
	}
	for i := range p {
		p[i] = byte(offset)
	}
	return len(p), nil
}

func (m *mockSMBFile) Seek(_ context.Context, offset int64, whence int) (int64, error) {
	m.mu.Lock()
	m.seeks++
	m.mu.Unlock()
	if whence == io.SeekStart {
		return offset, nil
	}
	return offset, nil
}

func (m *mockSMBFile) Close(context.Context) error {
	m.mu.Lock()
	m.closes++
	m.mu.Unlock()
	return m.closeErr
}

func (m *mockSMBFile) counts() (int, int, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reads, m.seeks, m.closes
}

func TestReadaheadCloseReleasesInflightOnce(t *testing.T) {
	f := &mockSMBFile{closeErr: errors.New("close failed")}
	var inflight atomic.Int32
	r := newReadahead(context.Background(), f, &inflight)
	if got := inflight.Load(); got != 1 {
		t.Fatalf("inflight after create = %d, want 1", got)
	}
	if err := r.Close(); err == nil || err.Error() != "close failed" {
		t.Fatalf("first Close error = %v", err)
	}
	if err := r.Close(); err == nil || err.Error() != "close failed" {
		t.Fatalf("second Close error = %v", err)
	}
	_, _, closes := f.counts()
	if closes != 1 {
		t.Fatalf("SMB Close calls = %d, want 1", closes)
	}
	if got := inflight.Load(); got != 0 {
		t.Fatalf("inflight after Close = %d, want 0", got)
	}
}

func TestReadaheadSeekUsesAbsoluteOffsets(t *testing.T) {
	f := &mockSMBFile{}
	var inflight atomic.Int32
	r := newReadahead(context.Background(), f, &inflight)
	if _, err := r.(io.Seeker).Seek(123, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1)
	if _, err := r.Read(buf); err != nil {
		t.Fatal(err)
	}
	// Close waits for all prefetch requests, so the request count is stable.
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	reads, seeks, _ := f.counts()
	if reads != readaheadInflight {
		t.Fatalf("ReadAt calls = %d, want %d", reads, readaheadInflight)
	}
	if seeks != 1 {
		t.Fatalf("Seek calls = %d, want 1", seeks)
	}
	f.mu.Lock()
	foundStart := false
	for _, offset := range f.offsets {
		if offset == 123 {
			foundStart = true
		}
	}
	f.mu.Unlock()
	if !foundStart {
		t.Fatalf("ReadAt offsets %v do not contain seek offset 123", f.offsets)
	}
}

func TestReadaheadCloseCancelsBlockedRead(t *testing.T) {
	f := &mockSMBFile{block: true}
	var inflight atomic.Int32
	r := newReadahead(context.Background(), f, &inflight)
	readDone := make(chan error, 1)
	go func() {
		_, err := r.Read(make([]byte, 1))
		readDone <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		reads, _, _ := f.counts()
		if reads == readaheadInflight {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("read requests did not start")
		}
		time.Sleep(time.Millisecond)
	}
	closeDone := make(chan error, 1)
	go func() { closeDone <- r.Close() }()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close deadlocked with blocked ReadAt")
	}
	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Read did not return after Close")
	}
	if got := inflight.Load(); got != 0 {
		t.Fatalf("inflight after Close = %d, want 0", got)
	}
}

func TestReadaheadConcurrentClose(t *testing.T) {
	f := &mockSMBFile{}
	var inflight atomic.Int32
	r := newReadahead(context.Background(), f, &inflight)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := r.Close(); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	_, _, closes := f.counts()
	if closes != 1 {
		t.Fatalf("SMB Close calls = %d, want 1", closes)
	}
	if got := inflight.Load(); got != 0 {
		t.Fatalf("inflight after Close = %d, want 0", got)
	}
}
