package adapter

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"

	. "github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/extension/adapter/runtime"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
)

type Instance struct {
	rt *runtime.Runtime
}

func NewInstance(wasm []byte, permissions ...string) (*Instance, error) {
	opts, err := mounts(permissions)
	if err != nil {
		return nil, err
	}
	rt, err := runtime.New(wasm, append(opts, runtime.WithExports(func(b *runtime.HostModuleBuilder) {
		exportShared(b, permissions)
		exportAuthentication(b)
		exportAuthorisation(b)
		exportMiddleware(b)
		exportHttp(b)
	}))...)
	if err != nil {
		return nil, err
	}
	if err := rt.Call(context.Background(), "init", appKey{}, nil); err != nil {
		rt.Close()
		return nil, err
	}
	return &Instance{rt: rt}, nil
}

func (in *Instance) Provides(capability string) bool {
	return in.rt.HasExport("capability_" + capability)
}

type appKey struct{}

type httpKey struct{}
type httpData struct {
	ctx *App
	r   *http.Request
	w   http.ResponseWriter
}

func stateHttp(ctx context.Context) *httpData {
	d, _ := ctx.Value(httpKey{}).(*httpData)
	return d
}

func withHttp(ctx context.Context, app *App, w http.ResponseWriter, r *http.Request) context.Context {
	return context.WithValue(ctx, httpKey{}, &httpData{ctx: app, r: r, w: w})
}

func exportShared(b *runtime.HostModuleBuilder, permissions []string) {
	b.Export("log", func(ctx context.Context, mem runtime.IMemory, level, ptr, length uint32) {
		msg := string(mem.Read(ptr, length))
		switch level {
		case 1:
			utils.Log.Error("%s", msg)
		case 2:
			utils.Log.Warning("%s", msg)
		case 3:
			utils.Log.Info("%s", msg)
		default:
			utils.Log.Debug("%s", msg)
		}
	}).Export("resp_status", func(ctx context.Context, code uint32) {
		stateHttp(ctx).w.WriteHeader(int(code))
	}).Export("resp_header", func(ctx context.Context, mem runtime.IMemory, kPtr, kLen, vPtr, vLen uint32) {
		stateHttp(ctx).w.Header().Set(
			string(mem.Read(kPtr, kLen)),
			string(mem.Read(vPtr, vLen)),
		)
	}).Export("resp_write", func(ctx context.Context, mem runtime.IMemory, ptr, length uint32) {
		stateHttp(ctx).w.Write(mem.Read(ptr, length))
	}).Export("req_method", func(ctx context.Context, mem runtime.IMemory, outPtr, outCap uint32) uint32 {
		return mem.WriteString(outPtr, outCap, stateHttp(ctx).r.Method)
	}).Export("req_path", func(ctx context.Context, mem runtime.IMemory, outPtr, outCap uint32) uint32 {
		return mem.WriteString(outPtr, outCap, stateHttp(ctx).r.URL.Path)
	}).Export("req_header", func(ctx context.Context, mem runtime.IMemory, nPtr, nLen, outPtr, outCap uint32) uint32 {
		name := string(mem.Read(nPtr, nLen))
		if http.CanonicalHeaderKey(name) == "Host" {
			return mem.WriteString(outPtr, outCap, stateHttp(ctx).r.Host)
		}
		return mem.WriteString(outPtr, outCap, stateHttp(ctx).r.Header.Get(name))
	}).Export("req_url_query", func(ctx context.Context, mem runtime.IMemory, nPtr, nLen, outPtr, outCap uint32) uint32 {
		return mem.WriteString(outPtr, outCap, stateHttp(ctx).r.URL.Query().Get(string(mem.Read(nPtr, nLen))))
	}).Export("app_body", func(ctx context.Context, mem runtime.IMemory, outPtr, outCap uint32) uint32 {
		body := stateHttp(ctx).ctx.Body
		byt, err := json.Marshal(body)
		if err != nil || body == nil {
			return mem.WriteString(outPtr, outCap, "{}")
		}
		return mem.Write(outPtr, outCap, byt)
	}).Export("app_session", func(ctx context.Context, mem runtime.IMemory, outPtr, outCap uint32) uint32 {
		session := stateHttp(ctx).ctx.Session
		byt, err := json.Marshal(session)
		if err != nil || session == nil {
			return mem.WriteString(outPtr, outCap, "{}")
		}
		return mem.Write(outPtr, outCap, byt)
	}).Export("env_get", func(ctx context.Context, mem runtime.IMemory, kPtr, kLen, outPtr, outCap uint32) uint32 {
		key := string(mem.Read(kPtr, kLen))
		if !slices.Contains(permissions, "env://"+key) {
			return 0
		}
		return mem.WriteString(outPtr, outCap, os.Getenv(key))
	})
}
