package plg_handler_mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	. "github.com/mickael-kerjean/filestash/server/plugin/plg_handler_mcp/types"
)

// A ping reply is an empty-method JSON-RPC response to the server's own 15s
// ping. It carries no user work, so it must not create (or borrow) a backend:
// with the shared one-minute SFTP cache that used to open a new SSH session
// every 15s for an idle MCP session.
func TestSSEPingReplyDoesNotCreateBackend(t *testing.T) {
	srv := &Server{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/sse", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer invalid-token")
	w := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		srv.sseHandler(nil, w, req)
		close(done)
	}()

	var session UserSession
	deadline := time.Now().Add(5 * time.Second)
	for {
		body := w.Body.String()
		if i := strings.Index(body, "sessionId="); i >= 0 {
			id := strings.TrimSpace(strings.SplitN(body[i+len("sessionId="):], "\n", 2)[0])
			session = srv.GetSession(id)
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("sse endpoint event was never written")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// The reply to the server's ping (Ping.ID == 0).
	session.Chan <- JSONRPCRequest{JSONRPC: "2.0", ID: session.Ping.ID}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("sse handler did not stop on request cancellation")
	}

	body := w.Body.String()
	if strings.Contains(body, "\"error\"") {
		t.Fatalf("ping reply created a backend and produced an error response:\n%s", body)
	}
}
