package files

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	. "github.com/mickael-kerjean/filestash/server/pkg/config"
	. "github.com/mickael-kerjean/filestash/server/pkg/core"
	. "github.com/mickael-kerjean/filestash/server/pkg/kernel"
	. "github.com/mickael-kerjean/filestash/server/pkg/mime"
	. "github.com/mickael-kerjean/filestash/server/pkg/utils"

	"github.com/mickael-kerjean/filestash/server/pkg/journal"
	"github.com/mickael-kerjean/filestash/server/pkg/permissions"
)

var bufferPool = sync.Pool{
	New: func() any {
		return new([]byte)
	},
}

// closeOnceReader makes ownership explicit when a hook or the cache closes a
// reader and the handler's deferred cleanup runs afterwards. The optional
// interfaces are preserved because FileCat and its plugins use Seek/ReadAt.
type closeOnceReader struct {
	io.ReadCloser
	once sync.Once
	err  error
}

func (r *closeOnceReader) Close() error {
	r.once.Do(func() { r.err = r.ReadCloser.Close() })
	return r.err
}

type closeOnceSeeker struct {
	*closeOnceReader
	io.Seeker
}

type closeOnceReaderAt struct {
	*closeOnceReader
	io.ReaderAt
}

type closeOnceSeekerReaderAt struct {
	*closeOnceReader
	io.Seeker
	io.ReaderAt
}

func FileCat(ctx *App, res http.ResponseWriter, req *http.Request) {
	var (
		file           io.ReadCloser
		fileMutation   bool        = false
		contentLength  int64       = -1
		isRangeRequest bool        = req.Header.Get("Range") != ""
		isCacheMiss    bool        = false
		query          url.Values  = req.URL.Query()
		header         http.Header = res.Header()
	)
	// Keep every reader created by the backend, cache, or a content hook.
	// A hook may replace or close its input, so closing only the final reader
	// can leak the original SMB handle.
	var readers []io.ReadCloser
	trackReader := func(r io.ReadCloser) io.ReadCloser {
		if r == nil {
			return nil
		}
		wrapped := &closeOnceReader{ReadCloser: r}
		seeker, hasSeeker := r.(io.Seeker)
		readerAt, hasReaderAt := r.(io.ReaderAt)
		var tracked io.ReadCloser = wrapped
		switch {
		case hasSeeker && hasReaderAt:
			tracked = &closeOnceSeekerReaderAt{closeOnceReader: wrapped, Seeker: seeker, ReaderAt: readerAt}
		case hasSeeker:
			tracked = &closeOnceSeeker{closeOnceReader: wrapped, Seeker: seeker}
		case hasReaderAt:
			tracked = &closeOnceReaderAt{closeOnceReader: wrapped, ReaderAt: readerAt}
		}
		readers = append(readers, tracked)
		return tracked
	}
	defer func() {
		for i := len(readers) - 1; i >= 0; i-- {
			_ = readers[i].Close()
		}
	}()

	http.SetCookie(res, &http.Cookie{
		Name:   "download",
		Value:  "",
		MaxAge: -1,
		Path:   "/",
	})
	if permissions.CanRead(ctx) == false {
		Log.Debug("cat::permission 'permission denied'")
		SendErrorResult(res, ErrPermissionDenied)
		return
	}
	path, err := PathBuilder(ctx, query.Get("path"))
	if err != nil {
		Log.Debug("cat::path '%s'", err.Error())
		SendErrorResult(res, err)
		return
	}
	cmd := "cat"
	if req.Method == http.MethodHead {
		cmd = "stat"
	}
	op := journal.PublishFS(ctx, req, cmd, path)
	defer op.Close(res)

	for _, auth := range Hooks.Get.AuthorisationMiddleware() {
		if req.Method == http.MethodHead {
			if err = auth.Stat(ctx, path); err != nil {
				SendErrorResult(res, ErrNotAuthorized)
				return
			}
		} else if err = auth.Cat(ctx, path); err != nil {
			SendErrorResult(res, ErrNotAuthorized)
			return
		}
	}

	// use our cache if necessary (range request) when possible
	var mtime string
	if isRangeRequest {
		if finfo, err := ctx.Backend.Stat(path); err == nil {
			mtime = strconv.FormatInt(finfo.ModTime().Unix(), 10)
		}
		if f, size, ok := cache.Open(ctx, path, mtime); ok {
			file = trackReader(f)
			contentLength = size
		}
	}

	// perform the actual `cat` if needed
	mType := GetMimeType(query.Get("path"))
	if file == nil {
		if file, err = ctx.Backend.Cat(path); err != nil {
			file = trackReader(file)
			if req.Method == http.MethodHead {
				if finfo, err := ctx.Backend.Stat(path); err == nil && finfo.IsDir() {
					if finfo.ModTime().Unix() > 0 {
						header.Set("Last-Modified", finfo.ModTime().UTC().Format(http.TimeFormat))
					}
					header.Set("Content-Type", "inode/directory")
					res.WriteHeader(http.StatusNoContent)
					return
				}
			}
			Log.Debug("cat::backend err=%q", err)
			SendErrorResult(res, err)
			return
		}
		file = trackReader(file)
		if mType == "application/javascript" {
			mType = "text/plain"
		}
		header.Set("Content-Type", mType)
		if isRangeRequest {
			isCacheMiss = true
		}
	}
	// plugin hooks
	thumb := query.Get("thumbnail")
	if thumb == "true" {
		fileMutation = true
		if finfo, err := ctx.Backend.Stat(path); err == nil && finfo.ModTime().Unix() > 0 {
			lm := finfo.ModTime().UTC().Format(http.TimeFormat)
			if lm == req.Header.Get("If-Modified-Since") {
				res.WriteHeader(http.StatusNotModified)
				return
			}
			header.Set("Last-Modified", lm)
		}
		for plgMType, plgHandler := range Hooks.Get.Thumbnailer() {
			if plgMType != mType {
				continue
			}
			f, generateErr := plgHandler.Generate(file, ctx, &res, req)
			f = trackReader(f)
			file, err = f, generateErr
			if err != nil {
				if req.Context().Err() == nil {
					Log.Debug("cat::thumbnailer '%s'", err.Error())
				}
				SendErrorResult(res, err)
				return
			}
			break
		}
	}
	for _, obj := range Hooks.Get.ProcessFileContentBeforeSend() {
		f, changed, err := obj(file, ctx, &res, req)
		f = trackReader(f)
		if err != nil {
			Log.Debug("cat::hooks '%s'", err.Error())
			SendErrorResult(res, err)
			return
		} else if changed {
			file = f
			fileMutation = true
		}
	}

	// The extra complexity is to support: https://en.wikipedia.org/wiki/Progressive_download
	// => range request requires a seeker to work, some backend support it, some don't. 2 strategies:
	// 1. backend support Seek: use what the current backend gives us
	// 2. backend doesn't support Seek: build up a cache so that subsequent call don't trigger multiple downloads
	if isRangeRequest && isCacheMiss {
		if obj, ok := file.(io.Seeker); ok == true {
			if size, err := obj.Seek(0, io.SeekEnd); err == nil {
				if _, err = obj.Seek(0, io.SeekStart); err == nil {
					contentLength = size
				}
			}
		} else {
			f, size, cacheErr := cache.Create(ctx, path, mtime, file)
			tracked := trackReader(f)
			file, contentLength, err = tracked, size, cacheErr
			if err != nil {
				Log.Debug("cat::range '%s'", err.Error())
				SendErrorResult(res, err)
				return
			}
		}
	}

	// Range request: find how much data we need to send
	var ranges [][]int64
	if isRangeRequest {
		ranges = make([][]int64, 0)
		for _, r := range strings.Split(strings.TrimPrefix(req.Header.Get("Range"), "bytes="), ",") {
			r = strings.TrimSpace(r)
			if r == "" {
				continue
			}
			var start int64 = -1
			var end int64 = -1
			sides := strings.Split(r, "-")
			if len(sides) == 2 {
				if start, err = strconv.ParseInt(sides[0], 10, 64); err != nil || start < 0 {
					start = 0
				}
				if end, err = strconv.ParseInt(sides[1], 10, 64); err != nil || end < start {
					end = contentLength - 1
				}
			}
			if start != -1 && end != -1 && end-start >= 0 {
				ranges = append(ranges, []int64{start, end})
			}
		}
	} else if fileMutation == false && contentLength < 0 {
		if finfo, err := ctx.Backend.Stat(path); err == nil {
			if finfo.ModTime().Unix() > 0 {
				header.Set("Last-Modified", finfo.ModTime().UTC().Format(http.TimeFormat))
			}
			if finfo.IsDir() {
				header.Set("Content-Type", "inode/directory")
				if req.Method == http.MethodHead {
					res.WriteHeader(http.StatusNoContent)
					return
				}
				SendErrorResult(res, ErrNotFound)
				return
			}
			contentLength = finfo.Size()
		}
	}

	// publish headers
	if contentLength >= 0 {
		header.Set("Content-Length", strconv.FormatInt(contentLength, 10))
	}
	if disable_csp() == false {
		header.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'; font-src data:; script-src-elem 'self'")
	}
	if fname := query.Get("name"); fname != "" {
		header.Set("Content-Disposition", "attachment; filename=\""+fname+"\"")
	}
	header.Set("Accept-Ranges", "bytes")
	header.Set("Vary", "Accept")

	if req.Method == http.MethodHead {
		return
	}
	size := 32
	if thumb != "true" {
		switch Config.Get("general.buffer_size").String() {
		case "small":
			size = 32
		case "medium":
			size = 128
		case "large":
			size = 2 * 1024
		}
	}
	buf := bufferPool.Get().(*[]byte)
	if len(*buf) < size*1024 {
		*buf = make([]byte, size*1024)
	}
	defer bufferPool.Put(buf)
	if f, ok := file.(io.ReadSeeker); ok && len(ranges) > 0 {
		if _, err = f.Seek(ranges[0][0], io.SeekStart); err == nil {
			header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", ranges[0][0], ranges[0][1], contentLength))
			header.Set("Content-Length", strconv.FormatInt(ranges[0][1]-ranges[0][0]+1, 10))
			res.WriteHeader(http.StatusPartialContent)
			io.CopyBuffer(res, io.LimitReader(f, ranges[0][1]-ranges[0][0]+1), *buf)
		} else {
			res.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		}
	} else if strings.Contains(req.Header.Get("Accept"), "application/vnd.filestash.delta.rdiff") {
		header.Set("Cache-Control", "no-store")
		header.Set("Content-Type", "application/vnd.filestash.delta.rdiff")
		header.Del("Content-Length")
		hasher := sha256.New()
		if err = rdiffSignature(io.TeeReader(file, hasher), res); err == nil {
			_, err = res.Write(hasher.Sum(nil))
		}
	} else {
		io.CopyBuffer(res, file, *buf)
	}
}
