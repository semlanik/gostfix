package web

import (
	"errors"
	"slices"
	"strings"
	"testing"

	apiv1 "gostfix/api/gostfix/v1"

	"google.golang.org/grpc/codes"
)

func TestSendingAccount(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))

	account, err := client.GetAccount(t.Context(), &apiv1.GetAccountRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(account.ReceiveOnly) != 0 {
		t.Errorf("receive only %v, want none", account.ReceiveOnly)
	}
	if len(account.Mailboxes) != 2 || !slices.Contains(account.Mailboxes, alice) || !slices.Contains(account.Mailboxes, "alias@example.com") {
		t.Errorf("mailboxes %v", account.Mailboxes)
	}

	st.receiveOnly[alice] = []string{"alias@example.com"}
	account, err = client.GetAccount(t.Context(), &apiv1.GetAccountRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(account.ReceiveOnly, []string{"alias@example.com"}) {
		t.Errorf("receive only %v", account.ReceiveOnly)
	}
	if len(account.Mailboxes) != 2 || !slices.Contains(account.Mailboxes, alice) || !slices.Contains(account.Mailboxes, "alias@example.com") {
		t.Errorf("mailboxes %v", account.Mailboxes)
	}
}

func TestSendingRefused(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	sent := sender(srv, nil)
	st.receiveOnly[alice] = []string{alice}
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))

	_, err := client.SendMail(t.Context(), &apiv1.SendMailRequest{
		Mailbox: alice, To: []string{"bob@example.net"},
	})
	wantCode(t, err, codes.PermissionDenied, apiv1.Reason_REASON_SENDING_OFF)
	if len(*sent) != 0 || len(st.savedMails) != 0 {
		t.Fatalf("sent %v, saved %v", *sent, st.savedMails)
	}

	_, err = client.SendMail(t.Context(), &apiv1.SendMailRequest{
		Mailbox: "alias@example.com", To: []string{"bob@example.net"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(*sent) != 1 {
		t.Fatalf("sent %v, want one", *sent)
	}
}

func TestSendingSwitch(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	sent := sender(srv, nil)
	conn := aliceClient(t, srv)
	settings := apiv1.NewSettingsServiceClient(conn)
	mail := apiv1.NewMailServiceClient(conn)

	if _, err := settings.SetSending(t.Context(), &apiv1.SetSendingRequest{Mailbox: alice, On: false}); err != nil {
		t.Fatal(err)
	}
	_, err := mail.SendMail(t.Context(), &apiv1.SendMailRequest{
		Mailbox: alice, To: []string{"bob@example.net"},
	})
	wantCode(t, err, codes.PermissionDenied, apiv1.Reason_REASON_SENDING_OFF)
	if len(*sent) != 0 {
		t.Fatalf("sent %v, want none", *sent)
	}

	if _, err := settings.SetSending(t.Context(), &apiv1.SetSendingRequest{Mailbox: alice, On: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := mail.SendMail(t.Context(), &apiv1.SendMailRequest{
		Mailbox: alice, To: []string{"bob@example.net"},
	}); err != nil {
		t.Fatal(err)
	}
	if len(*sent) != 1 {
		t.Fatalf("sent %v, want one", *sent)
	}
}

func TestSendingOfOthers(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	st.emails["bob@example.com"] = []string{"bob@example.com"}
	client := apiv1.NewSettingsServiceClient(aliceClient(t, srv))

	for _, mailbox := range []string{"bob@example.com", ""} {
		_, err := client.SetSending(t.Context(), &apiv1.SetSendingRequest{Mailbox: mailbox})
		wantCode(t, err, codes.InvalidArgument, none)
	}
	if len(st.receiveOnly["bob@example.com"]) != 0 {
		t.Errorf("receive only %v, want empty", st.receiveOnly["bob@example.com"])
	}
}

func TestSendingStorageFails(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	sent := sender(srv, nil)
	st.sendingErr = errors.New("secret detail")
	conn := aliceClient(t, srv)
	settings := apiv1.NewSettingsServiceClient(conn)
	mail := apiv1.NewMailServiceClient(conn)

	_, err := mail.GetAccount(t.Context(), &apiv1.GetAccountRequest{})
	wantCode(t, err, codes.Internal, none)
	if strings.Contains(err.Error(), "secret detail") {
		t.Errorf("error %q contains storage detail", err)
	}

	_, err = mail.SendMail(t.Context(), &apiv1.SendMailRequest{
		Mailbox: alice, To: []string{"bob@example.net"},
	})
	wantCode(t, err, codes.Internal, none)
	if strings.Contains(err.Error(), "secret detail") {
		t.Errorf("error %q contains storage detail", err)
	}

	_, err = settings.SetSending(t.Context(), &apiv1.SetSendingRequest{Mailbox: alice, On: false})
	wantCode(t, err, codes.Internal, none)
	if strings.Contains(err.Error(), "secret detail") {
		t.Errorf("error %q contains storage detail", err)
	}
	if len(*sent) != 0 {
		t.Fatalf("sent %v, want none", *sent)
	}
}
