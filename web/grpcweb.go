package web

import (
	"encoding/binary"
	"net/http"
	"strings"
)

// serveGRPCWeb answers a request of a browser. gRPC-Web is gRPC, but the trailers
// with the result are the last part of the body: scripts can't read real ones.
func serveGRPCWeb(grpc http.Handler, w http.ResponseWriter, r *http.Request) {
	r = r.Clone(r.Context())
	r.ProtoMajor, r.ProtoMinor = 2, 0 // grpc-go wants it, but doesn't need it for this
	r.Header.Set("Content-Type", strings.Replace(r.Header.Get("Content-Type"), "grpc-web", "grpc", 1))
	t := &webWriter{w: w, header: http.Header{}}
	grpc.ServeHTTP(t, r)
	t.finish()
}

// webWriter has its own header, because grpc-go also writes the trailers there.
type webWriter struct {
	w      http.ResponseWriter
	header http.Header
	sent   bool
	failed bool // the answer isn't gRPC
}

func isTrailer(name string) bool {
	switch name {
	case "Trailer", "Grpc-Status", "Grpc-Message", "Grpc-Status-Details-Bin":
		return true
	}
	return strings.HasPrefix(name, http.TrailerPrefix)
}

func (t *webWriter) Header() http.Header { return t.header }

func (t *webWriter) WriteHeader(code int) {
	if t.sent {
		return
	}
	t.sent = true
	t.failed = code != http.StatusOK
	h := t.w.Header()
	for name, values := range t.header {
		if !isTrailer(name) {
			h[name] = values
		}
	}
	h.Set("Content-Type", strings.Replace(t.header.Get("Content-Type"), "application/grpc", "application/grpc-web", 1))
	h.Set("X-Accel-Buffering", "no") // nginx would keep the messages of a stream back
	t.w.WriteHeader(code)
}

func (t *webWriter) Write(data []byte) (int, error) {
	t.WriteHeader(http.StatusOK)
	return t.w.Write(data)
}

func (t *webWriter) Flush() {
	t.WriteHeader(http.StatusOK)
	_ = http.NewResponseController(t.w).Flush()
}

// finish sends the trailers in a frame of their own.
func (t *webWriter) finish() {
	if t.failed {
		return
	}
	var text []byte
	for name, values := range t.header {
		if name == "Trailer" || !isTrailer(name) {
			continue
		}
		name = strings.ToLower(strings.TrimPrefix(name, http.TrailerPrefix))
		for _, value := range values {
			text = append(text, name+": "+value+"\r\n"...)
		}
	}
	frame := binary.BigEndian.AppendUint32([]byte{0x80}, uint32(len(text)))
	_, _ = t.Write(append(frame, text...))
	t.Flush()
}
