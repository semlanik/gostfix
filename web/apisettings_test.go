package web

import (
	"bytes"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"testing"

	apiv1 "gostfix/api/gostfix/v1"
	"gostfix/common"
	"gostfix/mailcrypt"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func TestAPIUpdateAccount(t *testing.T) {
	srv, st, au, _, _ := newTestServer(t, false)
	client := apiv1.NewSettingsServiceClient(aliceClient(t, srv))
	if _, err := client.UpdateAccount(t.Context(), &apiv1.UpdateAccountRequest{OldPassword: fakePassword, FullName: "Alice New"}); err != nil {
		t.Fatal(err)
	}
	if st.users[alice].FullName != "Alice New" || len(au.loggedOutOthers) != 0 {
		t.Errorf("%v, ended sessions %v", st.users[alice], au.loggedOutOthers)
	}
	for name, test := range map[string]struct {
		request *apiv1.UpdateAccountRequest
		code    codes.Code
		reason  apiv1.Reason
	}{
		"wrong password": {&apiv1.UpdateAccountRequest{OldPassword: "x", FullName: "Eve"}, codes.PermissionDenied, apiv1.Reason_REASON_WRONG_PASSWORD},
		"long name":      {&apiv1.UpdateAccountRequest{OldPassword: fakePassword, FullName: strings.Repeat("a", 128)}, codes.InvalidArgument, none},
		"empty name":     {&apiv1.UpdateAccountRequest{OldPassword: fakePassword, FullName: " "}, codes.InvalidArgument, none},
		"long password":  {&apiv1.UpdateAccountRequest{OldPassword: fakePassword, Password: strings.Repeat("a", 73)}, codes.InvalidArgument, none},
		"short password": {&apiv1.UpdateAccountRequest{OldPassword: fakePassword, Password: "x", FullName: "Eve"}, codes.InvalidArgument, none},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := client.UpdateAccount(t.Context(), test.request)
			wantCode(t, err, test.code, test.reason)
			if st.users[alice].FullName != "Alice New" {
				t.Errorf("%v", st.users[alice])
			}
		})
	}
	st.actionErr = common.ErrUserChanged
	_, err := client.UpdateAccount(t.Context(), &apiv1.UpdateAccountRequest{OldPassword: fakePassword, FullName: "Alice"})
	wantCode(t, err, codes.FailedPrecondition, apiv1.Reason_REASON_ACCOUNT_CHANGED)
	if _, err := client.GetEncryption(t.Context(), &apiv1.GetEncryptionRequest{}); err != nil {
		t.Errorf("the session ended: %v", err)
	}
}

func TestAPINewPassword(t *testing.T) {
	srv, _, au, _, _ := newTestServer(t, false)
	client := apiv1.NewSettingsServiceClient(aliceClient(t, srv))
	key := new(mailcrypt.AccountKey)
	srv.keys.put(alice, "tok-"+alice, key)
	srv.keys.touch(alice, "other")
	own, other := newSubscriber(alice, "tok-"+alice), newSubscriber(alice, "other")
	srv.notifier.add(alice, own)
	srv.notifier.add(alice, other)
	change := func() error {
		_, err := client.UpdateAccount(t.Context(), &apiv1.UpdateAccountRequest{OldPassword: fakePassword, Password: "new-password"})
		return err
	}
	if err := change(); err != nil || !slices.Equal(au.loggedOutOthers, []string{alice + " tok-" + alice}) {
		t.Errorf("%v, ended sessions %v", err, au.loggedOutOthers)
	}
	select {
	case <-other.done:
	default:
		t.Error("the page of another session is still connected")
	}
	select {
	case <-own.done:
		t.Error("the own page isn't connected anymore")
	default:
	}
	if srv.keys.get(alice) != key {
		t.Error("the keys are locked")
	}
	if srv.keys.remove(alice, "tok-"+alice); srv.keys.get(alice) != nil {
		t.Error("the other session still keeps the keys")
	}
	// The password is changed then, the user has to know both.
	au.logoutOthersErr = errors.New("secret detail")
	last := newSubscriber(alice, "last")
	srv.notifier.add(alice, last)
	err := change()
	wantCode(t, err, codes.Internal, none)
	if !strings.Contains(err.Error(), "password was changed") || strings.Contains(err.Error(), "secret") {
		t.Error(err)
	}
	select {
	case <-last.done:
	default:
		t.Error("the page of another session is still connected after the error")
	}
}

func TestAPIEncryption(t *testing.T) {
	on := []common.MailboxEncryption{{Email: alice, State: common.EncryptionOn, Total: 10, Remaining: 3, Failed: 1, Waiting: true}}
	want := []*apiv1.MailboxEncryption{{Mailbox: alice, State: "on", Total: 10, Remaining: 3, Failed: 1, Waiting: true}}
	for name, test := range map[string]struct {
		forbidden bool
		mailboxes []common.MailboxEncryption
		key       *mailcrypt.AccountKey
		want      *apiv1.GetEncryptionResponse
	}{
		"nothing":   {want: &apiv1.GetEncryptionResponse{Allowed: true}},
		"forbidden": {forbidden: true, want: &apiv1.GetEncryptionResponse{}},
		"locked":    {mailboxes: on, want: &apiv1.GetEncryptionResponse{Allowed: true, Locked: true, Mailboxes: want}},
		"unlocked":  {mailboxes: on, key: new(mailcrypt.AccountKey), want: &apiv1.GetEncryptionResponse{Allowed: true, Mailboxes: want}},
		"off": {mailboxes: []common.MailboxEncryption{{Email: alice, State: common.EncryptionOff}},
			want: &apiv1.GetEncryptionResponse{Allowed: true, Mailboxes: []*apiv1.MailboxEncryption{{Mailbox: alice, State: "off"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			srv, st, _, _, _ := newTestServer(t, false)
			srv.cfg.EncryptionForbidden, st.encryption, st.key = test.forbidden, test.mailboxes, test.key
			got, err := apiv1.NewSettingsServiceClient(aliceClient(t, srv)).GetEncryption(t.Context(), &apiv1.GetEncryptionRequest{})
			if err != nil || !proto.Equal(got, test.want) {
				t.Errorf("%v, %v", got, err)
			}
		})
	}
	srv, st, _, _, _ := newTestServer(t, false)
	st.encryptionErr = errors.New("secret detail")
	_, err := apiv1.NewSettingsServiceClient(aliceClient(t, srv)).GetEncryption(t.Context(), &apiv1.GetEncryptionRequest{})
	wantCode(t, err, codes.Internal, none)
	if strings.Contains(err.Error(), "secret") {
		t.Error(err)
	}
}

func TestAPIEncryptionActions(t *testing.T) {
	const mailbox = "private@example.com"
	set := func(on bool) func(*testing.T, apiv1.SettingsServiceClient) (string, error) {
		return func(t *testing.T, c apiv1.SettingsServiceClient) (string, error) {
			answer, err := c.SetEncryption(t.Context(), &apiv1.SetEncryptionRequest{Password: fakePassword, Mailbox: mailbox, On: on})
			return answer.GetRecoveryKey(), err
		}
	}
	for name, test := range map[string]struct {
		do       func(*testing.T, apiv1.SettingsServiceClient) (string, error)
		call     string
		recovery string
		resumed  int
		opens    bool
	}{
		"on":  {set(true), "set " + alice + " " + mailbox + " true", "recover-me", 0, true},
		"off": {set(false), "set " + alice + " " + mailbox + " false", "recover-me", 0, true},
		"recovery": {func(t *testing.T, c apiv1.SettingsServiceClient) (string, error) {
			answer, err := c.CreateRecoveryKey(t.Context(), &apiv1.CreateRecoveryKeyRequest{Password: fakePassword})
			return answer.GetRecoveryKey(), err
		}, "recovery " + alice, "recover-me", 0, false},
		"unlock": {func(t *testing.T, c apiv1.SettingsServiceClient) (string, error) {
			_, err := c.UnlockKeys(t.Context(), &apiv1.UnlockKeysRequest{Password: fakePassword, RecoveryKey: "recover-me"})
			return "", err
		}, "unlock " + alice + " recover-me", "", 1, true},
	} {
		t.Run(name, func(t *testing.T) {
			srv, st, _, _, _ := newTestServer(t, false)
			client := apiv1.NewSettingsServiceClient(aliceClient(t, srv))
			st.recovery, st.key, st.calls, st.resumed = "recover-me", new(mailcrypt.AccountKey), nil, nil
			recovery, err := test.do(t, client)
			if err != nil || recovery != test.recovery || !slices.Equal(st.calls, []string{test.call}) || len(st.resumed) != test.resumed {
				t.Errorf("%q, %v, calls %q, resumed %q", recovery, err, st.calls, st.resumed)
			}
			if opened := srv.keys.get(alice) == st.key; opened != test.opens {
				t.Errorf("keys open: %v", opened)
			}
		})
	}
	// Turned off while the keys were locked: old ones of the session are wrong.
	srv, st, _, _, _ := newTestServer(t, false)
	st.key = new(mailcrypt.AccountKey)
	client := apiv1.NewSettingsServiceClient(aliceClient(t, srv))
	st.key = nil
	if _, err := set(false)(t, client); err != nil || srv.keys.get(alice) != nil {
		t.Errorf("%v, keys open: %v", err, srv.keys.get(alice) != nil)
	}
}

func TestAPIEncryptionErrors(t *testing.T) {
	for name, test := range map[string]struct {
		err    error
		code   codes.Code
		reason apiv1.Reason
	}{
		"forbidden":          {common.ErrEncryptionForbidden, codes.PermissionDenied, apiv1.Reason_REASON_ENCRYPTION_FORBIDDEN},
		"keys locked":        {common.ErrKeysLocked, codes.FailedPrecondition, apiv1.Reason_REASON_KEYS_LOCKED},
		"user changed":       {common.ErrUserChanged, codes.FailedPrecondition, apiv1.Reason_REASON_ACCOUNT_CHANGED},
		"wrong recovery key": {common.ErrWrongRecoveryKey, codes.InvalidArgument, apiv1.Reason_REASON_WRONG_RECOVERY_KEY},
		"unknown mailbox":    {common.ErrUnknownMailbox, codes.InvalidArgument, none},
		"other":              {errors.New("x"), codes.Internal, none},
		"wrong password":     {nil, codes.PermissionDenied, apiv1.Reason_REASON_WRONG_PASSWORD},
	} {
		t.Run(name, func(t *testing.T) {
			srv, st, _, _, _ := newTestServer(t, false)
			st.key = new(mailcrypt.AccountKey)
			client := apiv1.NewSettingsServiceClient(aliceClient(t, srv))
			st.actionErr = test.err
			password := fakePassword
			if test.err == nil {
				password = "wrong"
			}
			_, set := client.SetEncryption(t.Context(), &apiv1.SetEncryptionRequest{Password: password, Mailbox: alice, On: true})
			_, create := client.CreateRecoveryKey(t.Context(), &apiv1.CreateRecoveryKeyRequest{Password: password})
			_, unlock := client.UnlockKeys(t.Context(), &apiv1.UnlockKeysRequest{Password: password})
			for _, err := range []error{set, create, unlock} {
				wantCode(t, err, test.code, test.reason)
			}
			if open, want := srv.keys.get(alice) != nil, test.err != common.ErrKeysLocked; open != want {
				t.Errorf("keys open: %v", open)
			}
			if len(st.resumed) > 1 { // the login
				t.Errorf("resumed %v", st.resumed)
			}
		})
	}
}

type safeBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}

func TestAPISettingsLogNoSecrets(t *testing.T) {
	srv, st, au, _, _ := newTestServer(t, false)
	client := apiv1.NewSettingsServiceClient(aliceClient(t, srv))
	st.password, st.actionErr = "super-secret-password", errors.New("internal failure")
	output, old := new(safeBuffer), log.Writer()
	log.SetOutput(output)
	defer log.SetOutput(old)
	_, _ = client.UnlockKeys(t.Context(), &apiv1.UnlockKeysRequest{Password: "super-secret-password", RecoveryKey: "super-secret-recovery-key"})
	_, _ = client.SetEncryption(t.Context(), &apiv1.SetEncryptionRequest{Password: "super-secret-password", Mailbox: alice})
	_, _ = client.CreateRecoveryKey(t.Context(), &apiv1.CreateRecoveryKeyRequest{Password: "super-secret-password"})
	update := &apiv1.UpdateAccountRequest{OldPassword: "super-secret-password", Password: "super-secret-new"}
	_, _ = client.UpdateAccount(t.Context(), update)
	st.actionErr, au.logoutOthersErr = nil, errors.New("no logout")
	_, _ = client.UpdateAccount(t.Context(), update)
	output.mu.Lock()
	defer output.mu.Unlock()
	if text := output.String(); strings.Count(text, "internal failure") != 4 || !strings.Contains(text, "no logout") || strings.Contains(text, "super-secret") {
		t.Errorf("log: %s", text)
	}
}
