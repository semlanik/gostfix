package web

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	apiv1 "gostfix/api/gostfix/v1"
	"gostfix/common"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	apiPrefix = "/gostfix.v1."

	// frameHeader is in front of each message.
	frameHeader = 5

	// backgroundHeader marks calls that the page makes on its own. They don't
	// extend the session.
	backgroundHeader = "Gostfix-Background"
)

// publicMethods work without a session.
var publicMethods = map[string]bool{
	apiv1.RegistrationService_CheckName_FullMethodName: true,
}

// apiCall is what the methods know about the request.
type apiCall struct {
	user, token string

	mu      sync.Mutex
	control *http.ResponseController // nil at the end: a method may run longer than its request
}

type apiCallKey struct{}

// callOf returns an empty call for a context without one.
func callOf(ctx context.Context) *apiCall {
	if call, ok := ctx.Value(apiCallKey{}).(*apiCall); ok {
		return call
	}
	return &apiCall{}
}

// limitWriting drops a client that doesn't read until then.
func (c *apiCall) limitWriting(limit time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.control != nil {
		_ = c.control.SetWriteDeadline(time.Now().Add(limit))
	}
}

// end also takes the limit back, other requests of the connection have none.
func (c *apiCall) end() {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.control.SetWriteDeadline(time.Time{})
	c.control = nil
}

func (s *Server) newGRPCServer() *grpc.Server {
	// grpc-go runs methods in goroutines of their own: without recover a panic
	// would end the whole program, with the delivery of mails.
	server := grpc.NewServer(
		grpc.MaxRecvMsgSize(maxMailBody),
		grpc.UnaryInterceptor(func(ctx context.Context, request any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (answer any, err error) {
			defer recoverMethod(info.FullMethod, &err)
			return handler(ctx, request)
		}),
		grpc.StreamInterceptor(func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
			defer recoverMethod(info.FullMethod, &err)
			return handler(srv, stream)
		}),
	)
	apiv1.RegisterMailServiceServer(server, &mailAPI{s: s})
	apiv1.RegisterSettingsServiceServer(server, &settingsAPI{s: s})
	apiv1.RegisterRegistrationServiceServer(server, &registrationAPI{s: s})
	return server
}

func recoverMethod(method string, err *error) {
	if problem := recover(); problem != nil {
		log.Printf("Panic in %s: %v\n%s", method, problem, debug.Stack())
		*err = internalError
	}
}

// serveAPI is the only way to the methods.
func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "Only POST", http.StatusMethodNotAllowed)
		return
	}
	web := false
	switch r.Header.Get("Content-Type") {
	case "application/grpc", "application/grpc+proto":
	case "application/grpc-web", "application/grpc-web+proto":
		web = true
	default:
		http.Error(w, "Only gRPC and gRPC-Web", http.StatusUnsupportedMediaType)
		return
	}

	call := &apiCall{control: http.NewResponseController(w)}
	defer call.end()
	if !publicMethods[r.URL.Path] {
		call.user, call.token = s.extractAuth(w, r)
		if err := s.checkSession(r, call.user, call.token); err != nil {
			refuse(w, r, err)
			return
		}
	}

	limit := int64(maxBody)
	if r.URL.Path == apiv1.MailService_SendMail_FullMethodName {
		limit = maxMailBody
	}
	limit += frameHeader
	if r.ContentLength > limit {
		refuse(w, r, status.Error(codes.ResourceExhausted, "The request is too large"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if r.URL.Path == apiv1.MailService_DownloadAttachment_FullMethodName {
		call.limitWriting(downloadTimeout)
	}

	r = r.WithContext(context.WithValue(r.Context(), apiCallKey{}, call))
	if web {
		serveGRPCWeb(s.grpc, w, r)
	} else {
		s.grpc.ServeHTTP(w, r)
	}
}

// checkSession extends the session only for calls that the user made.
func (s *Server) checkSession(r *http.Request, user, token string) error {
	valid, err := s.authenticator.Check(user, token)
	if err != nil {
		log.Printf("Unable to check the session: %v", err)
		return errUnavailable
	}
	if !valid {
		s.endSession(user, token)
		return errSignedOut
	}
	if r.URL.Path != apiv1.MailService_Subscribe_FullMethodName && r.Header.Get(backgroundHeader) == "" {
		s.authenticator.Extend(user, token)
		s.keys.touch(user, token)
	}
	return nil
}

var (
	errSignedOut   = status.Error(codes.Unauthenticated, "You are not signed in")
	errUnavailable = status.Error(codes.Unavailable, "The server can't answer now, try again")
	internalError  = status.Error(codes.Internal, "The server couldn't do it")
)

// refuse answers without grpc-go, which would read the body. The status in the
// headers is known to gRPC and gRPC-Web. The texts have only ASCII and no "%".
func refuse(w http.ResponseWriter, r *http.Request, err error) {
	h := w.Header()
	h.Set("Content-Type", r.Header.Get("Content-Type"))
	h.Set("Grpc-Status", strconv.Itoa(int(status.Code(err))))
	h.Set("Grpc-Message", status.Convert(err).Message())
	w.WriteHeader(http.StatusOK)
}

// apiError has a detail if a reason tells more than the code.
func apiError(code codes.Code, reason apiv1.Reason, text string) error {
	st := status.New(code, text)
	if reason != apiv1.Reason_REASON_UNSPECIFIED {
		if detailed, err := st.WithDetails(&apiv1.ErrorDetail{Reason: reason}); err == nil {
			st = detailed
		}
	}
	return st.Err()
}

var storageErrors = []struct {
	err    error
	code   codes.Code
	reason apiv1.Reason
	text   string
}{
	{common.ErrWrongPassword, codes.PermissionDenied, apiv1.Reason_REASON_WRONG_PASSWORD, "The password is wrong"},
	{common.ErrEncryptionForbidden, codes.PermissionDenied, apiv1.Reason_REASON_ENCRYPTION_FORBIDDEN, "The administrator doesn't allow encrypted mailboxes"},
	{common.ErrWrongRecoveryKey, codes.InvalidArgument, apiv1.Reason_REASON_WRONG_RECOVERY_KEY, "The recovery key is wrong"},
	{common.ErrUnknownMailbox, codes.InvalidArgument, apiv1.Reason_REASON_UNSPECIFIED, "Unknown mailbox"},
	{common.ErrKeysLocked, codes.FailedPrecondition, apiv1.Reason_REASON_KEYS_LOCKED, "The keys are locked, enter your recovery key first"},
	{common.ErrMailLocked, codes.FailedPrecondition, apiv1.Reason_REASON_MAIL_LOCKED, "It is encrypted and the keys are locked"},
	{common.ErrUserChanged, codes.FailedPrecondition, apiv1.Reason_REASON_ACCOUNT_CHANGED, "Your account was changed meanwhile, try again"},
	{common.ErrTrashChanged, codes.FailedPrecondition, apiv1.Reason_REASON_TRASH_CHANGED, "The trash has changed meanwhile, nothing was deleted"},
	{common.ErrMailNotInTrash, codes.FailedPrecondition, apiv1.Reason_REASON_TRASH_CHANGED, "The mail isn't in the trash anymore, it was not deleted"},
	{common.ErrMailNotFound, codes.NotFound, apiv1.Reason_REASON_UNSPECIFIED, "There is no such mail"},
	{common.ErrSearchTooLong, codes.DeadlineExceeded, apiv1.Reason_REASON_UNSPECIFIED, "The search took too long"},
	{os.ErrNotExist, codes.NotFound, apiv1.Reason_REASON_UNSPECIFIED, "It doesn't exist"},
}

// storageError logs an error that says something about the server, the client only
// gets a general one. what is for the log, like "read the mail".
func storageError(what string, err error) error {
	for _, known := range storageErrors {
		if errors.Is(err, known.err) {
			return apiError(known.code, known.reason, known.text)
		}
	}
	log.Printf("Unable to %s: %v", what, err)
	if mongo.IsTimeout(err) || mongo.IsNetworkError(err) {
		return errUnavailable
	}
	return internalError
}

// validText replaces what isn't UTF-8. Old mails have it, and protobuf refuses it.
func validText(text string) string {
	return strings.ToValidUTF8(text, "\uFFFD")
}
