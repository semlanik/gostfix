/*
 * MIT License
 *
 * Copyright (c) 2020 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy of this
 * software and associated documentation files (the "Software"), to deal in the Software
 * without restriction, including without limitation the rights to use, copy, modify,
 * merge, publish, distribute, sublicense, and/or sell copies of the Software, and
 * to permit persons to whom the Software is furnished to do so, subject to the following
 * conditions:
 *
 * The above copyright notice and this permission notice shall be included in all copies
 * or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED,
 * INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR
 * PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE
 * FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR
 * OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER
 * DEALINGS IN THE SOFTWARE.
 */

package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"gostfix/auth"
	"gostfix/common"
	"gostfix/config"
	"gostfix/db"
	"gostfix/internal/build"
	"gostfix/mailcrypt"
	"gostfix/service"

	"github.com/gorilla/sessions"
	"google.golang.org/grpc"
)

// thisBuild is only shown to users who are signed in: the commit tells strangers
// which fixes are missing. Tests replace it.
var thisBuild = build.ThisBuild

const (
	CookieSessionToken = "gostfix_session"
)

// WebStorage is the subset of db.Storage required by the web server.
type WebStorage interface {
	AddUser(user, password, fullName string) error
	ChangeUser(user, oldPassword, password, fullName string) error
	GetUserInfo(user string) (*common.UserInfo, error)
	GetEmails(user string) ([]string, error)
	CheckEmailExists(email string) bool
	GetFolders(email string) []*common.Folder
	GetEmailStats(user, email, folder string) (*common.FolderStat, error)
	GetMailList(user, email, folder string, frame *common.Frame) ([]*common.MailMetadata, error)
	SearchMails(ctx context.Context, user, email, folder string, all bool, words []string, page, pageSize int) (*common.FoundMails, error)
	ReadMail(user, id string, key *mailcrypt.AccountKey) (*common.MailMetadata, error)
	SaveMail(email, folder string, m *common.Mail, read bool) error
	SetRead(user, id string, read bool) error
	UpdateMail(user, id string, mailMap any) error
	DeleteMail(user, mailId string) error
	TrashScope(user, email string) (total int, scope string, err error)
	EmptyTrash(user, email, scope string) (common.EmptiedTrash, error)
	OpenAttachment(user, id string, key *mailcrypt.AccountKey) (*db.Attachment, error)
	OpenKeys(user, password string) (*mailcrypt.AccountKey, error)
	ReceiveOnly(user string) ([]string, error)
	SetSending(user, email string, on bool) error
	Encryption(user string) ([]common.MailboxEncryption, error)
	SetEncryption(user, password, email string, on bool) (recovery string, key *mailcrypt.AccountKey, err error)
	NewRecoveryKey(user, password string) (string, error)
	RecoverKeys(user, password, recovery string) (*mailcrypt.AccountKey, error)
	ResumeConversions(user string, key *mailcrypt.AccountKey)
	RegisterNotifier(notifier common.Notifier)
}

// WebAuthenticator is the subset of auth.Authenticator required by the web server.
type WebAuthenticator interface {
	CheckUser(user, password string) error
	Login(user, password string) (string, bool)
	Logout(user, token string) error
	// Verify is for requests of the user: it extends the session.
	Verify(user, token string) bool
	Extend(user, token string)
	// Check doesn't extend it. An error says nothing about the session.
	Check(user, token string) (bool, error)
	// LogoutOthers ends all sessions but the one of the token.
	LogoutOthers(user, token string) error
	CheckPrivileges(user string, privilege int) (bool, error)
}

// ServerDeps holds injectable dependencies for constructing a Server.
type ServerDeps struct {
	Config        *config.GostfixConfig
	Storage       WebStorage
	Authenticator WebAuthenticator
	Scanner       common.Scanner
	Watcher       service.NanoServiceWatcher
	TemplatesDir  string
	StaticDir     string
	SessionKey    []byte // for the cookies, nil: a random one
	MailSender    func(host, user, token, from string, to []string, rawMessage string) error
}

type Server struct {
	cfg           *config.GostfixConfig
	authenticator WebAuthenticator
	fileServer    http.Handler
	keys          *keyring
	templater     *Templater
	sessionStore  *sessions.CookieStore
	storage       WebStorage
	notifier      *webNotifier
	scanner       common.Scanner
	watcher       service.NanoServiceWatcher
	httpServer    *http.Server
	mailSender    func(host, user, token, from string, to []string, rawMessage string) error

	// certificate is nil without TLS.
	certificate *certLoader
	origins     *http.CrossOriginProtection
	downloads   *downloadLimit
	grpc        *grpc.Server

	mu      sync.Mutex
	lastErr string
}

func NewServer(dbCfg config.DatabaseConfig, scanner common.Scanner, watcher service.NanoServiceWatcher) (*Server, error) {
	cfg := config.ConfigInstance()
	storage, err := db.NewStorage(dbCfg,
		db.WithAttachmentsPath(cfg.AttachmentsPath),
		db.WithVMailboxBase(cfg.VMailboxBase),
		db.WithEncryptionForbidden(cfg.EncryptionForbidden),
	)
	if err != nil {
		return nil, fmt.Errorf("unable to initialize mail storage: %w", err)
	}

	authenticator, err := auth.NewAuthenticator(dbCfg, cfg.WebSessionExpireTime)
	if err != nil {
		return nil, fmt.Errorf("unable to initialize authenticator: %w", err)
	}

	return NewServerWithDeps(ServerDeps{
		Config:        cfg,
		Storage:       storage,
		Authenticator: authenticator,
		Scanner:       scanner,
		Watcher:       watcher,
		TemplatesDir:  "data/templates",
		StaticDir:     "data",
	})
}

func NewServerWithDeps(deps ServerDeps) (*Server, error) {
	cfg := deps.Config
	if cfg == nil {
		cfg = config.ConfigInstance()
	}

	templatesDir := deps.TemplatesDir
	if templatesDir == "" {
		templatesDir = "data/templates"
	}
	staticDir := deps.StaticDir
	if staticDir == "" {
		staticDir = "data"
	}

	templater, err := NewTemplater(templatesDir, staticDir)
	if err != nil {
		return nil, fmt.Errorf("unable to initialize templater: %w", err)
	}

	sessionKey := deps.SessionKey
	if len(sessionKey) == 0 {
		sessionKey = make([]byte, 64)
		_, _ = rand.Read(sessionKey)
	}
	// The cookie has the token, which is also a password for sending. So it is
	// encrypted, too.
	blockKey := sha256.Sum256(append([]byte("gostfix cookie"), sessionKey...))
	sessionStore := sessions.NewCookieStore(sessionKey, blockKey[:])
	sessionStore.Options.HttpOnly = true
	sessionStore.Options.SameSite = http.SameSiteLaxMode
	sessionStore.Options.Secure = false // see saveSession

	s := &Server{
		cfg:           cfg,
		authenticator: deps.Authenticator,
		templater:     templater,
		fileServer:    http.FileServer(staticFiles{http.Dir(staticDir)}),
		keys:          newKeyring(cfg.WebSessionExpireTime),
		sessionStore:  sessionStore,
		storage:       deps.Storage,
		notifier:      NewWebNotifier(),
		scanner:       deps.Scanner,
		watcher:       deps.Watcher,
		mailSender:    deps.MailSender,
		origins:       http.NewCrossOriginProtection(),
		downloads:     newDownloadLimit(),
	}

	s.grpc = s.newGRPCServer()
	if s.storage != nil {
		s.storage.RegisterNotifier(s.notifier)
	}
	s.httpServer = &http.Server{
		Addr:              ":" + cfg.WebPort,
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       5 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
	}
	s.httpServer.RegisterOnShutdown(s.notifier.closeAll)
	if cfg.WebTLSCert != "" {
		s.certificate = &certLoader{certFile: cfg.WebTLSCert, keyFile: cfg.WebTLSKey}
		s.httpServer.TLSConfig = &tls.Config{
			MinVersion:     tls.VersionTLS12,
			GetCertificate: s.certificate.getCertificate,
		}
	} else {
		// A web server in front passes gRPC on with unencrypted HTTP/2.
		s.httpServer.Protocols = new(http.Protocols)
		s.httpServer.Protocols.SetHTTP1(true)
		s.httpServer.Protocols.SetUnencryptedHTTP2(true)
	}

	return s, nil
}

func (s *Server) activeConfig() *config.GostfixConfig {
	if s.cfg != nil {
		return s.cfg
	}
	return config.ConfigInstance()
}

// staticFiles has no lists of the files in a directory.
type staticFiles struct{ http.FileSystem }

func (files staticFiles) Open(name string) (http.File, error) {
	file, err := files.FileSystem.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil && info.IsDir() {
		err = fs.ErrNotExist
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

// contentPolicy also counts for the frame with a mail. The templates have inline
// scripts, and mails have remote pictures and inline styles.
const contentPolicy = "default-src 'self'; script-src 'self' 'unsafe-inline'; " +
	"style-src 'self' 'unsafe-inline'; font-src 'self' data:; " +
	"img-src 'self' data: https: http:; connect-src 'self'; object-src 'none'; base-uri 'self'; " +
	"form-action 'self'; frame-ancestors 'none'"

func setSecurityHeaders(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Content-Security-Policy", contentPolicy)
	h.Set("Cache-Control", "no-store")
}

// Limits of what a browser sends.
const (
	maxBody     = 1 << 20
	maxMailBody = 32 << 20 // of the API
)

// parseForm answers the request itself if it returns false. The handlers can use
// FormValue afterwards, which doesn't report errors.
func (s *Server) parseForm(w http.ResponseWriter, r *http.Request) bool {
	err := r.ParseForm()
	if err == nil {
		if err = r.ParseMultipartForm(maxBody); errors.Is(err, http.ErrNotMultipart) {
			err = nil
		}
	}
	if err == nil {
		return true
	}
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		s.error(http.StatusRequestEntityTooLarge, "The request is too large", w)
	} else {
		s.error(http.StatusBadRequest, "Invalid arguments", w)
	}
	return false
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	log.Printf("%s %s", r.Method, r.URL.Path)
	setSecurityHeaders(w.Header())
	if err := s.origins.Check(r); err != nil {
		s.error(http.StatusForbidden, "The request comes from another website", w)
		return
	}
	if strings.HasPrefix(r.URL.Path, apiPrefix) {
		s.serveAPI(w, r)
		return
	}
	urlParts := strings.Split(r.URL.Path, "/")[1:]
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)

	if len(urlParts) == 0 || urlParts[0] == "" {
		http.Redirect(w, r, "/m/0", http.StatusSeeOther)
		return
	}

	switch urlParts[0] {
	case "css", "assets", "js":
		// http.FileServer cleans the path itself, so "/css/../main.ini" would
		// leave the public directories.
		if path.Clean(r.URL.Path) != strings.TrimSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		// Browsers may keep a copy, but have to ask whether it is still the same.
		w.Header().Set("Cache-Control", "no-cache")
		s.fileServer.ServeHTTP(w, r)
	case "login":
		if s.parseForm(w, r) {
			s.handleLogin(w, r)
		}
	case "logout":
		s.handleLogout(w, r)
	case "register":
		if s.parseForm(w, r) {
			s.handleRegister(w, r)
		}
	default:
		s.handleSecure(w, r, urlParts)
	}
}

func (s *Server) handleSecure(w http.ResponseWriter, r *http.Request, urlParts []string) {
	user, token := s.extractAuth(w, r)
	if !s.authenticator.Verify(user, token) {
		s.endSession(user, token)
		if r.Method == http.MethodGet && urlParts[0] == "m" {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		} else {
			s.error(http.StatusUnauthorized, "You are not allowed to access this function", w)
		}
		return
	}
	s.keys.touch(user, token)

	switch strings.TrimSuffix(r.URL.Path, "/") {
	case "/settings":
		s.handleSettings(w, r, user)
	case "/admin":
		s.handleSecureZone(w, r, user)
	default:
		if urlParts[0] == "m" {
			s.handleMailboxRequest(w, r, user, urlParts)
		} else {
			s.error(http.StatusNotFound, "There is no such page", w)
		}
	}
}

func (s *Server) extractAuth(w http.ResponseWriter, r *http.Request) (user, token string) {
	session, err := s.sessionStore.Get(r, CookieSessionToken)
	if err != nil {
		log.Printf("Unable to read user session %s\n", err)
		return "", ""
	}
	user, _ = session.Values["user"].(string)
	token, _ = session.Values["token"].(string)
	return user, token
}

// saveSession stores the session in the cookie. Empty values end it.
func (s *Server) saveSession(w http.ResponseWriter, r *http.Request, user, token string) {
	session, err := s.sessionStore.Get(r, CookieSessionToken)
	if err != nil {
		// A cookie from before the last start. There is a new session anyway.
		log.Printf("The old session is replaced: %v", err)
	}
	session.Values["user"] = user
	session.Values["token"] = token
	// Browsers drop secure cookies of plain HTTP. These are options of this session,
	// not of the store.
	session.Options.Secure = r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
	if err := session.Save(r, w); err != nil {
		log.Printf("Unable to store the session: %v", err)
	}
}

// endSession forgets what the server keeps for a session.
func (s *Server) endSession(user, token string) {
	s.keys.remove(user, token)
	s.notifier.closeSession(user, token)
}

func (s *Server) error(code int, text string, w http.ResponseWriter) {
	w.WriteHeader(code)
	fmt.Fprint(w, s.templater.ExecuteError(&struct {
		Code    int
		Text    string
		Version string
	}{
		Code:    code,
		Text:    text,
		Version: build.Version,
	}))
}
