package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	apiv1 "gostfix/api/gostfix/v1"
	"gostfix/common"
	"gostfix/db"
	"gostfix/mailcrypt"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

// apiMethods calls do for all methods of the API, also for those of the future.
func apiMethods(do func(path string, method protoreflect.MethodDescriptor)) {
	services := apiv1.File_gostfix_v1_api_proto.Services()
	for i := range services.Len() {
		for j := range services.Get(i).Methods().Len() {
			method := services.Get(i).Methods().Get(j)
			do(fmt.Sprintf("/%s/%s", services.Get(i).FullName(), method.Name()), method)
		}
	}
}

func TestEveryMethodNeedsASession(t *testing.T) {
	public := map[string]bool{"/gostfix.v1.RegistrationService/CheckName": true} // think twice before you add one
	srv, _, _, _, _ := newTestServer(t, true)
	wrong := loginCookies(t, srv, alice, fakePassword)
	request(srv, http.MethodGet, "/logout", nil, wrong)
	count := 0
	for name, cookies := range map[string][]*http.Cookie{"no cookie": nil, "ended session": wrong} {
		conn := apiClient(t, srv, cookies)
		apiMethods(func(path string, method protoreflect.MethodDescriptor) {
			count++
			want := codes.Unauthenticated
			if public[path] {
				want = codes.OK
			}
			stream, err := conn.NewStream(t.Context(), &grpc.StreamDesc{ServerStreams: true}, path)
			if err == nil {
				if err = stream.SendMsg(dynamicpb.NewMessage(method.Input())); err == nil || errors.Is(err, io.EOF) {
					_ = stream.CloseSend()
					err = stream.RecvMsg(dynamicpb.NewMessage(method.Output()))
				}
			}
			if status.Code(err) != want {
				t.Errorf("%s, gRPC %s: %v", name, path, err)
			}
			code, _ := webCall(t, srv, cookies, path, dynamicpb.NewMessage(method.Input()), nil)
			if code != fmt.Sprint(int(want)) {
				t.Errorf("%s, gRPC-Web %s: %s", name, path, code)
			}
		})
	}
	if count != 2*16 {
		t.Errorf("%d calls", count)
	}
}

func TestAPITypes(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, true)
	const path = "/gostfix.v1.RegistrationService/CheckName"
	for _, contentType := range []string{"application/json", "application/proto", "application/connect+proto", "application/grpc+json",
		"application/grpc-web-text", "application/grpc-web-text+proto", "application/grpc-web+json", "application/x-www-form-urlencoded", "text/plain", ""} {
		r := webRequest(path, strings.NewReader("{}"), nil)
		r.Header.Set("Content-Type", contentType)
		rec := httptest.NewRecorder()
		if srv.ServeHTTP(rec, r); rec.Code != http.StatusUnsupportedMediaType {
			t.Errorf("%q: %d", contentType, rec.Code)
		}
	}
	for _, contentType := range []string{"application/grpc", "application/grpc+proto", "application/grpc-web", "application/grpc-web+proto"} {
		r := webRequest(path, bytes.NewReader(webFrame(t, &apiv1.CheckNameRequest{Name: "carol"})), nil)
		r.Header.Set("Content-Type", contentType)
		r.ProtoMajor, r.ProtoMinor = 2, 0
		rec := httptest.NewRecorder()
		if srv.ServeHTTP(rec, r); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != contentType {
			t.Errorf("%q: %d, %q", contentType, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodOptions} {
		rec := httptest.NewRecorder()
		if srv.ServeHTTP(rec, httptest.NewRequest(method, path, nil)); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d", method, rec.Code)
		}
	}
}

func TestAPIOtherWebsite(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, true)
	sent := sender(srv, nil)
	cookies := loginCookies(t, srv, alice, fakePassword)
	for name, test := range map[string]struct {
		header, value string
		want          int
	}{
		"own page":          {"Sec-Fetch-Site", "same-origin", http.StatusOK},
		"no browser":        {"", "", http.StatusOK},
		"another website":   {"Sec-Fetch-Site", "cross-site", http.StatusForbidden},
		"another subdomain": {"Sec-Fetch-Site", "same-site", http.StatusForbidden},
		"old browser":       {"Origin", "https://evil.example", http.StatusForbidden},
		"own page, old":     {"Origin", "http://example.com", http.StatusOK},
	} {
		*sent = nil
		r := webRequest(apiv1.MailService_SendMail_FullMethodName, bytes.NewReader(webFrame(t, &apiv1.SendMailRequest{Mailbox: alice, To: []string{"bob@example.net"}})), cookies)
		r.Header.Del("Sec-Fetch-Site")
		if test.header != "" {
			r.Header.Set(test.header, test.value)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)
		if rec.Code != test.want || (len(*sent) == 1) != (test.want == http.StatusOK) {
			t.Errorf("%s: %d, %d sent", name, rec.Code, len(*sent))
		}
	}
}

// unread notices when somebody reads a body.
type unread struct{ t *testing.T }

func (u unread) Read([]byte) (int, error) {
	u.t.Error("the body is read")
	return 0, io.EOF
}

func TestAPILimit(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, true)
	big := webFrame(t, &apiv1.CheckNameRequest{Name: strings.Repeat("a", maxBody+100)})
	const path = "/gostfix.v1.RegistrationService/CheckName"
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, webRequest(path, bytes.NewReader(big), nil))
	if code := webAnswer(t, rec, nil); code != "8" {
		t.Errorf("too large: %s", code)
	}
	r := webRequest(path, io.MultiReader(bytes.NewReader(big)), nil)
	if r.ContentLength != -1 {
		t.Fatal(r.ContentLength)
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, r)
	if code := webAnswer(t, rec, nil); code == "0" || code == "" {
		t.Errorf("too large without a length: %q", code)
	}
	r = webRequest("/gostfix.v1.MailService/SendMail", unread{t}, nil)
	r.ContentLength = 2 << 20
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, r)
	if code := webAnswer(t, rec, nil); code != "16" {
		t.Errorf("without a session: %s", code)
	}
}

// A database that is away for a moment must not sign out everybody.
func TestAPIWithoutDatabase(t *testing.T) {
	srv, st, au, _, _ := newTestServer(t, false)
	st.key = new(mailcrypt.AccountKey)
	cookies := loginCookies(t, srv, alice, fakePassword)
	call := func() string {
		code, _ := webCall(t, srv, cookies, "/gostfix.v1.MailService/UpdateMail", &apiv1.UpdateMailRequest{}, nil)
		return code
	}
	au.mu.Lock()
	au.checkErr = errors.New("no database")
	au.mu.Unlock()
	if code := call(); code != "14" {
		t.Errorf("without a database: %s", code)
	}
	au.mu.Lock()
	au.checkErr = nil
	au.mu.Unlock()
	if code := call(); code == "16" || code == "14" {
		t.Errorf("with the database again: %s", code)
	}
	if srv.keys.get(alice) == nil {
		t.Error("the keys are gone")
	}
}

// Without a database each check takes as long as its time limit.
func TestSessionIsCheckedOnce(t *testing.T) {
	srv, _, au, _, _ := newTestServer(t, false)
	cookies := loginCookies(t, srv, alice, fakePassword)
	for _, test := range []struct {
		name, code string
		prepare    func()
	}{
		{"valid", "0", func() {}},
		{"no database", "14", func() { au.checkErr = errors.New("no database") }},
		{"ended", "16", func() { au.checkErr = nil; delete(au.tokens, alice) }},
	} {
		test.prepare()
		before := au.checks
		code, _ := webCall(t, srv, cookies, apiv1.MailService_GetAccount_FullMethodName, &apiv1.GetAccountRequest{}, nil)
		if code != test.code || au.checks != before+1 {
			t.Errorf("%s: code %s, %d checks", test.name, code, au.checks-before)
		}
	}
}

func TestBackgroundDoesNotExtendSession(t *testing.T) {
	srv, _, au, _, _ := newTestServer(t, false)
	srv.keys = newKeyring(time.Hour)
	cookies := loginCookies(t, srv, alice, fakePassword)
	timer := func() *time.Timer {
		srv.keys.mu.Lock()
		defer srv.keys.mu.Unlock()
		if u := srv.keys.users[alice]; u != nil {
			return u.sessions["tok-"+alice]
		}
		return nil
	}
	call := func(background bool) string {
		r := webRequest("/gostfix.v1.MailService/UpdateMail", bytes.NewReader(webFrame(t, &apiv1.UpdateMailRequest{})), cookies)
		if background {
			r.Header.Set("gostfix-background", "1")
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)
		return webAnswer(t, rec, nil)
	}
	call(false)
	verifies, before := au.verifies, timer()
	if before == nil {
		t.Fatal("the session has no timer")
	}
	if code := call(true); code == "16" || au.verifies != verifies || timer() != before {
		t.Errorf("background: %s, %d checks that extend, new timer: %v", code, au.verifies-verifies, timer() != before)
	}
	if code := call(false); code == "16" || au.verifies != verifies+1 || timer() == before {
		t.Errorf("by the user: %s, %d checks that extend, new timer: %v", code, au.verifies-verifies, timer() != before)
	}
	delete(au.tokens, alice)
	for _, background := range []bool{true, false} {
		if code := call(background); code != "16" {
			t.Errorf("ended session, background %v: %s", background, code)
		}
	}
}

// A web server in front uses this, and gRPC programs without TLS.
func TestAPIUnencryptedHTTP2(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, true)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.httpServer.Serve(listener) }()
	defer srv.Stop()
	conn, err := grpc.NewClient(listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	answer, err := apiv1.NewRegistrationServiceClient(conn).CheckName(t.Context(), &apiv1.CheckNameRequest{Name: "carol"})
	if err != nil || !answer.Available {
		t.Errorf("%v, %v", answer, err)
	}
	res, err := http.Get("http://" + listener.Addr().String() + "/login")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.ProtoMajor != 1 {
		t.Errorf("the page: %s %s", res.Proto, res.Status)
	}
}

func TestCheckName(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, true)
	client := apiv1.NewRegistrationServiceClient(apiClient(t, srv, nil))
	for name, want := range map[string]bool{"carol": true, "alice": false, "alias": false, "../carol": false, "a/b": false, "a b": false, "": false} {
		answer, err := client.CheckName(t.Context(), &apiv1.CheckNameRequest{Name: name})
		if err != nil || answer.Available != want {
			t.Errorf("%q: %v, %v", name, answer, err)
		}
	}
	srv, _, _, _, _ = newTestServer(t, false)
	_, err := apiv1.NewRegistrationServiceClient(apiClient(t, srv, nil)).CheckName(t.Context(), &apiv1.CheckNameRequest{Name: "carol"})
	wantCode(t, err, codes.PermissionDenied, apiv1.Reason_REASON_REGISTRATION_DISABLED)
}

func TestStorageErrors(t *testing.T) {
	for _, test := range []struct {
		err    error
		code   codes.Code
		reason apiv1.Reason
	}{
		{common.ErrWrongPassword, codes.PermissionDenied, apiv1.Reason_REASON_WRONG_PASSWORD},
		{common.ErrEncryptionForbidden, codes.PermissionDenied, apiv1.Reason_REASON_ENCRYPTION_FORBIDDEN},
		{common.ErrWrongRecoveryKey, codes.InvalidArgument, apiv1.Reason_REASON_WRONG_RECOVERY_KEY},
		{common.ErrUnknownMailbox, codes.InvalidArgument, apiv1.Reason_REASON_UNSPECIFIED},
		{common.ErrKeysLocked, codes.FailedPrecondition, apiv1.Reason_REASON_KEYS_LOCKED},
		{common.ErrMailLocked, codes.FailedPrecondition, apiv1.Reason_REASON_MAIL_LOCKED},
		{common.ErrUserChanged, codes.FailedPrecondition, apiv1.Reason_REASON_ACCOUNT_CHANGED},
		{common.ErrMailNotFound, codes.NotFound, apiv1.Reason_REASON_UNSPECIFIED},
		{os.ErrNotExist, codes.NotFound, apiv1.Reason_REASON_UNSPECIFIED},
		{context.DeadlineExceeded, codes.Unavailable, apiv1.Reason_REASON_UNSPECIFIED},
		{mongo.CommandError{Labels: []string{"NetworkError"}}, codes.Unavailable, apiv1.Reason_REASON_UNSPECIFIED},
		{errors.New("other"), codes.Internal, apiv1.Reason_REASON_UNSPECIFIED},
	} {
		wantCode(t, storageError("test", test.err), test.code, test.reason)
		wantCode(t, storageError("test", fmt.Errorf("more: %w", test.err)), test.code, test.reason)
	}
}

func TestAPIErrorsTellNothing(t *testing.T) {
	for _, err := range []error{errors.New("secret"), fmt.Errorf("secret: %w", context.DeadlineExceeded), fmt.Errorf("secret: %w", common.ErrMailLocked)} {
		if text := storageError("test", err).Error(); strings.Contains(text, "secret") {
			t.Error(text)
		}
	}
}

// panicStorage stands for a mistake in a method.
type panicStorage struct{ *fakeWebStorage }

func (panicStorage) CheckEmailExists(string) bool { panic("a mistake") }

func (panicStorage) OpenAttachment(string, string, *mailcrypt.AccountKey) (*db.Attachment, error) {
	panic("a mistake")
}

func TestAPISurvivesPanic(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, true)
	srv.storage = panicStorage{st}
	client := apiv1.NewRegistrationServiceClient(apiClient(t, srv, nil))
	for range 2 {
		_, err := client.CheckName(t.Context(), &apiv1.CheckNameRequest{Name: "carol"})
		wantCode(t, err, codes.Internal, apiv1.Reason_REASON_UNSPECIFIED)
	}
	_, err := download(t.Context(), apiv1.NewMailServiceClient(aliceClient(t, srv)), "att1")
	wantCode(t, err, codes.Internal, apiv1.Reason_REASON_UNSPECIFIED)
}

// A method may still run when its request is over.
func TestAPICallAfterItsEnd(t *testing.T) {
	call := &apiCall{control: http.NewResponseController(httptest.NewRecorder())}
	call.end()
	call.limitWriting(time.Second)
}

// Compressed requests could be much larger than the limit.
func TestAPIRefusesCompression(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, true)
	r := webRequest("/gostfix.v1.RegistrationService/CheckName", bytes.NewReader([]byte{1, 0, 0, 0, 1, 0}), nil)
	r.Header.Set("Grpc-Encoding", "gzip")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, r)
	if code := webAnswer(t, rec, nil); code != "12" {
		t.Errorf("%s", code)
	}
}
