package web

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	apiv1 "gostfix/api/gostfix/v1"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// cookieHeader is the value of the header for these cookies.
func cookieHeader(cookies []*http.Cookie) string {
	var all []string
	for _, c := range cookies {
		all = append(all, c.Name+"="+c.Value)
	}
	return strings.Join(all, "; ")
}

// startAPI serves srv with HTTP/1.1 and HTTP/2 like a real server.
func startAPI(t *testing.T, srv *Server) *httptest.Server {
	t.Helper()
	ts := httptest.NewUnstartedServer(srv)
	ts.EnableHTTP2 = true
	ts.StartTLS()
	t.Cleanup(func() {
		srv.notifier.closeAll() // Close waits for open streams
		ts.CloseClientConnections()
		ts.Close()
	})
	return ts
}

// apiClient is an ordinary gRPC program with these cookies. It accepts answers of any size.
func apiClient(t *testing.T, srv *Server, cookies []*http.Cookie) *grpc.ClientConn {
	t.Helper()
	ts := startAPI(t, srv)
	signIn := func(ctx context.Context) context.Context {
		if len(cookies) == 0 {
			return ctx
		}
		return metadata.AppendToOutgoingContext(ctx, "cookie", cookieHeader(cookies))
	}
	conn, err := grpc.NewClient(ts.Listener.Addr().String(),
		grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{InsecureSkipVerify: true})),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(64<<20), grpc.MaxCallSendMsgSize(64<<20)),
		grpc.WithUnaryInterceptor(func(ctx context.Context, method string, in, out any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			return invoke(signIn(ctx), method, in, out, cc, opts...)
		}),
		grpc.WithStreamInterceptor(func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, open grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
			return open(signIn(ctx), desc, cc, method, opts...)
		}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// aliceClient is signed in as alice.
func aliceClient(t *testing.T, srv *Server) *grpc.ClientConn {
	t.Helper()
	return apiClient(t, srv, loginCookies(t, srv, alice, fakePassword))
}

func reasonOf(err error) apiv1.Reason {
	for _, detail := range status.Convert(err).Details() {
		if d, ok := detail.(*apiv1.ErrorDetail); ok {
			return d.Reason
		}
	}
	return apiv1.Reason_REASON_UNSPECIFIED
}

func wantCode(t *testing.T, err error, code codes.Code, reason apiv1.Reason) {
	t.Helper()
	if status.Code(err) != code || reasonOf(err) != reason {
		t.Errorf("error %v with %v, want %v with %v", err, reasonOf(err), code, reason)
	}
}

// webFrame is a message as gRPC and gRPC-Web send it.
func webFrame(t *testing.T, m proto.Message) []byte {
	t.Helper()
	data, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return append(binary.BigEndian.AppendUint32([]byte{0}, uint32(len(data))), data...)
}

// webRequest is a call of a browser.
func webRequest(method string, body io.Reader, cookies []*http.Cookie) *http.Request {
	r := httptest.NewRequest(http.MethodPost, method, body)
	r.Header.Set("Content-Type", "application/grpc-web+proto")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	for _, c := range cookies {
		r.AddCookie(c)
	}
	return r
}

// webCall makes a call of a browser that isn't a stream. answer may be nil.
func webCall(t *testing.T, srv *Server, cookies []*http.Cookie, method string, request, answer proto.Message) (code string, header http.Header) {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, webRequest(method, bytes.NewReader(webFrame(t, request)), cookies))
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: HTTP %d", method, rec.Code)
	}
	return webAnswer(t, rec, answer), rec.Header()
}

// webAnswer returns the number of the status, from the header or the last frame.
func webAnswer(t *testing.T, rec *httptest.ResponseRecorder, answer proto.Message) string {
	t.Helper()
	code := rec.Header().Get("Grpc-Status")
	for data := rec.Body.Bytes(); len(data) > 0; {
		if len(data) < 5 || len(data)-5 < int(binary.BigEndian.Uint32(data[1:5])) {
			t.Fatalf("a frame is cut: %q", data)
		}
		end := 5 + int(binary.BigEndian.Uint32(data[1:5]))
		if data[0]&0x80 == 0 {
			if answer != nil {
				if err := proto.Unmarshal(data[5:end], answer); err != nil {
					t.Fatal(err)
				}
			}
		} else {
			for _, line := range strings.Split(string(data[5:end]), "\r\n") {
				if value, ok := strings.CutPrefix(line, "grpc-status: "); ok {
					code = value
				}
			}
		}
		data = data[end:]
	}
	return code
}

// subscribe returns a stream after its first message, the page is registered then.
func subscribe(t *testing.T, conn *grpc.ClientConn, mailbox string) grpc.ServerStreamingClient[apiv1.SubscribeResponse] {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	stream, err := apiv1.NewMailServiceClient(conn).Subscribe(ctx, &apiv1.SubscribeRequest{Mailbox: mailbox})
	if err != nil {
		t.Fatal(err)
	}
	first, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if first.GetKeepAlive() == nil {
		t.Fatalf("the first message is %v", first)
	}
	return stream
}

// next returns the next message that isn't a KeepAlive, or the error that ended the stream.
func next(stream grpc.ServerStreamingClient[apiv1.SubscribeResponse]) (*apiv1.SubscribeResponse, error) {
	for {
		m, err := stream.Recv()
		if err != nil || m.GetKeepAlive() == nil {
			return m, err
		}
	}
}
