package web

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// echo is a service for the translation alone.
type echo struct {
	calls atomic.Int32
	next  chan struct{} // lets Two send its second message
	left  chan struct{} // closed when Two ends without it
}

func (e *echo) server() *grpc.Server {
	server := grpc.NewServer()
	method := func(name string, do func(context.Context, *wrapperspb.StringValue) (any, error)) grpc.MethodDesc {
		return grpc.MethodDesc{MethodName: name, Handler: func(_ any, ctx context.Context, decode func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
			in := new(wrapperspb.StringValue)
			if err := decode(in); err != nil {
				return nil, err
			}
			return do(ctx, in)
		}}
	}
	server.RegisterService(&grpc.ServiceDesc{ServiceName: "test.Echo", HandlerType: (*any)(nil),
		Methods: []grpc.MethodDesc{
			method("Say", func(ctx context.Context, in *wrapperspb.StringValue) (any, error) {
				e.calls.Add(1)
				_ = grpc.SetTrailer(ctx, metadata.Pairs("x-extra", "yes"))
				return in, nil
			}),
			method("Fail", func(context.Context, *wrapperspb.StringValue) (any, error) {
				st, err := status.New(codes.NotFound, "ä%").WithDetails(wrapperspb.String("detail"))
				if err != nil {
					return nil, err
				}
				return nil, st.Err()
			}),
		},
		Streams: []grpc.StreamDesc{{StreamName: "Two", ServerStreams: true, Handler: func(_ any, stream grpc.ServerStream) error {
			if err := stream.RecvMsg(new(wrapperspb.StringValue)); err != nil {
				return err
			}
			if err := stream.SendMsg(wrapperspb.String("one")); err != nil {
				return err
			}
			select {
			case <-e.next:
				return stream.SendMsg(wrapperspb.String("two"))
			case <-stream.Context().Done():
				close(e.left)
				return stream.Context().Err()
			}
		}}},
	}, struct{}{})
	return server
}

// forEachHTTP runs a test with HTTP/1.1 and HTTP/2.
func forEachHTTP(t *testing.T, test func(t *testing.T, e *echo, call func(ctx context.Context, method string, body []byte) *http.Response)) {
	for _, http2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("http2 %v", http2), func(t *testing.T) {
			e := &echo{next: make(chan struct{}), left: make(chan struct{})}
			server := e.server()
			ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { serveGRPCWeb(server, w, r) }))
			ts.EnableHTTP2 = http2
			ts.StartTLS()
			defer ts.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			test(t, e, func(over context.Context, method string, body []byte) *http.Response {
				if over == nil {
					over = ctx
				}
				r, err := http.NewRequestWithContext(over, http.MethodPost, ts.URL+"/test.Echo/"+method, bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				r.Header.Set("Content-Type", "application/grpc-web+proto")
				res, err := ts.Client().Do(r)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = res.Body.Close() })
				if res.StatusCode != http.StatusOK || (res.ProtoMajor == 2) != http2 {
					t.Fatalf("%s %s", res.Proto, res.Status)
				}
				return res
			})
		})
	}
}

func readFrame(t *testing.T, body io.Reader) (flag byte, data []byte) {
	t.Helper()
	head := make([]byte, 5)
	if _, err := io.ReadFull(body, head); err != nil {
		t.Fatalf("no frame: %v", err)
	}
	data = make([]byte, binary.BigEndian.Uint32(head[1:]))
	if _, err := io.ReadFull(body, data); err != nil {
		t.Fatalf("half a frame: %v", err)
	}
	return head[0], data
}

func wantText(t *testing.T, body io.Reader, want string) {
	t.Helper()
	flag, data := readFrame(t, body)
	m := new(wrapperspb.StringValue)
	if err := proto.Unmarshal(data, m); err != nil || flag != 0 || m.Value != want {
		t.Errorf("flag %x, %q, %v, want %q", flag, m.Value, err, want)
	}
}

// trailersOf reads the last frame, nothing may follow.
func trailersOf(t *testing.T, res *http.Response) string {
	t.Helper()
	flag, data := readFrame(t, res.Body)
	if rest, err := io.ReadAll(res.Body); flag != 0x80 || len(rest) != 0 || err != nil {
		t.Errorf("flag %x, then %q, %v", flag, rest, err)
	}
	return string(data)
}

func hasLine(text, line string) bool {
	return slices.Contains(strings.Split(text, "\r\n"), line)
}

func TestWebUnary(t *testing.T) {
	forEachHTTP(t, func(t *testing.T, e *echo, call func(context.Context, string, []byte) *http.Response) {
		res := call(nil, "Say", webFrame(t, wrapperspb.String("hi")))
		wantText(t, res.Body, "hi")
		if text := trailersOf(t, res); !hasLine(text, "grpc-status: 0") || !hasLine(text, "x-extra: yes") {
			t.Errorf("trailers %q", text)
		}
		if got := res.Header.Get("Content-Type"); got != "application/grpc-web+proto" {
			t.Errorf("Content-Type %q", got)
		}
		// A client would take them for the result before the messages.
		for name := range res.Header {
			if name == "Grpc-Status" || name == "Trailer" || name == "X-Extra" || strings.HasPrefix(name, "Trailer:") {
				t.Errorf("header %s: %q", name, res.Header[name])
			}
		}
		if len(res.Trailer) != 0 {
			t.Errorf("real trailers %v", res.Trailer)
		}
	})
}

func TestWebError(t *testing.T) {
	forEachHTTP(t, func(t *testing.T, e *echo, call func(context.Context, string, []byte) *http.Response) {
		text := trailersOf(t, call(nil, "Fail", webFrame(t, wrapperspb.String(""))))
		for _, line := range []string{"grpc-status: 5\r\n", "grpc-message: %C3%A4%25\r\n", "grpc-status-details-bin: "} {
			if !strings.Contains(text, line) {
				t.Errorf("no %q in %q", line, text)
			}
		}
	})
}

// grpc-go answers with plain text before it knows the method.
func TestWebRefusedRequest(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	r := webRequest("/gostfix.v1.MailService/GetAccount", strings.NewReader(""), loginCookies(t, srv, alice, fakePassword))
	r.Header.Set("Grpc-Timeout", "wrong")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, r)
	if rec.Code != http.StatusBadRequest || rec.Body.Len() == 0 || strings.ContainsAny(rec.Body.String(), "\x00\x80") {
		t.Errorf("%d %q", rec.Code, rec.Body)
	}
}

func TestWebStream(t *testing.T) {
	forEachHTTP(t, func(t *testing.T, e *echo, call func(context.Context, string, []byte) *http.Response) {
		res := call(nil, "Two", webFrame(t, wrapperspb.String("")))
		wantText(t, res.Body, "one") // the second one isn't sent yet
		close(e.next)
		wantText(t, res.Body, "two")
		if text := trailersOf(t, res); !strings.Contains(text, "grpc-status: 0\r\n") {
			t.Errorf("trailers %q", text)
		}
		if res.Header.Get("X-Accel-Buffering") != "no" {
			t.Error("nginx would keep the messages back")
		}
	})
}

func TestWebClientLeaves(t *testing.T) {
	forEachHTTP(t, func(t *testing.T, e *echo, call func(context.Context, string, []byte) *http.Response) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		res := call(ctx, "Two", webFrame(t, wrapperspb.String("")))
		wantText(t, res.Body, "one")
		cancel()
		select {
		case <-e.left:
		case <-time.After(3 * time.Second):
			t.Error("the method doesn't notice it")
		}
	})
}

func TestWebBrokenBody(t *testing.T) {
	forEachHTTP(t, func(t *testing.T, e *echo, call func(context.Context, string, []byte) *http.Response) {
		for name, body := range map[string][]byte{"empty": nil, "short": {0, 0, 0}, "longer than it is": {0, 0xff, 0xff, 0xff, 0xff, 1}, "compressed": {1, 0, 0, 0, 1, 1}} {
			if text := trailersOf(t, call(nil, "Say", body)); !strings.Contains(text, "grpc-status: ") || strings.Contains(text, "grpc-status: 0\r\n") {
				t.Errorf("%s: trailers %q", name, text)
			}
		}
		if e.calls.Load() != 0 {
			t.Error("the method was called")
		}
	})
}
