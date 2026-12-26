package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/mail"
	"slices"
	"strings"
	"testing"
	"time"

	apiv1 "gostfix/api/gostfix/v1"
	"gostfix/mailcrypt"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type sentMail struct {
	user, token, from, message string
	to                         []string
}

// sender records what is sent and returns err.
func sender(srv *Server, err error) *[]sentMail {
	var sent []sentMail
	srv.mailSender = func(_, user, token, from string, to []string, message string) error {
		sent = append(sent, sentMail{user, token, from, message, to})
		return err
	}
	return &sent
}

func TestAPISendMail(t *testing.T) {
	for _, mailbox := range []string{alice, "alias@example.com"} {
		srv, st, _, _, _ := newTestServer(t, false)
		sent := sender(srv, nil)
		_, err := apiv1.NewMailServiceClient(aliceClient(t, srv)).SendMail(t.Context(), &apiv1.SendMailRequest{
			Mailbox: mailbox, To: []string{"bob@example.net"}, Cc: []string{" carol@example.net, ,bob@example.net "},
			Bcc: []string{"dave@example.net"}, Subject: "s", Text: "A & B",
		})
		if err != nil || len(*sent) != 1 || len(st.savedMails) != 1 {
			t.Fatalf("%v, sent %v, saved %v", err, *sent, st.savedMails)
		}
		m := (*sent)[0]
		if m.user != alice || m.token != "tok-"+alice || m.from != mailbox || strings.Contains(m.message, "dave") {
			t.Errorf("%+v", m)
		}
		if want := []string{"bob@example.net", "carol@example.net", "dave@example.net"}; !slices.Equal(m.to, want) {
			t.Errorf("to %v", m.to)
		}
		if want := mailbox + " Sent true"; st.savedIn[0] != want {
			t.Errorf("saved in %q, want %q", st.savedIn[0], want)
		}
		saved := st.savedMails[0]
		if h := saved.Header; h.From != mailbox || h.Bcc != "dave@example.net" || h.Subject != "s" || saved.Body.PlainText != "A &amp; B" {
			t.Errorf("saved %v", saved)
		}
	}
}

func TestAPISendMailRefused(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	sent := sender(srv, nil)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	bob := []string{"bob@example.net"}
	for name, test := range map[string]struct {
		request *apiv1.SendMailRequest
		code    codes.Code
	}{
		"nobody":          {&apiv1.SendMailRequest{Mailbox: alice}, codes.InvalidArgument},
		"wrong to":        {&apiv1.SendMailRequest{Mailbox: alice, To: []string{"bob@example.net", "wrong"}}, codes.InvalidArgument},
		"wrong cc":        {&apiv1.SendMailRequest{Mailbox: alice, To: bob, Cc: []string{"wrong"}}, codes.InvalidArgument},
		"wrong bcc":       {&apiv1.SendMailRequest{Mailbox: alice, To: bob, Bcc: []string{"wrong"}}, codes.InvalidArgument},
		"foreign mailbox": {&apiv1.SendMailRequest{Mailbox: "bob@example.com", To: bob}, codes.NotFound},
		"no mailbox":      {&apiv1.SendMailRequest{To: bob}, codes.NotFound},
	} {
		if _, err := client.SendMail(t.Context(), test.request); status.Code(err) != test.code {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(*sent)+len(st.savedMails) != 0 {
		t.Errorf("sent %v, saved %v", *sent, st.savedMails)
	}
}

func TestAPISendHeaderInjection(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	sent := sender(srv, nil)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	if _, err := client.SendMail(t.Context(), &apiv1.SendMailRequest{Mailbox: alice, To: []string{"bob@example.net"}, Subject: "a\r\nBcc: x@example.net"}); err != nil {
		t.Fatal(err)
	}
	m, err := mail.ReadMessage(strings.NewReader((*sent)[0].message))
	if err != nil || m.Header.Get("Bcc") != "" || slices.Contains((*sent)[0].to, "x@example.net") {
		t.Errorf("%v, %v", *sent, err)
	}
	if _, err := client.SendMail(t.Context(), &apiv1.SendMailRequest{Mailbox: alice, To: []string{"bob@example.net\r\nBcc: x@example.net"}}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("address: %v", err)
	}
}

func TestAPISendFails(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	sender(srv, errors.New("secret detail"))
	_, err := apiv1.NewMailServiceClient(aliceClient(t, srv)).SendMail(t.Context(), &apiv1.SendMailRequest{Mailbox: alice, To: []string{"bob@example.net"}})
	wantCode(t, err, codes.Internal, none)
	if strings.Contains(err.Error(), "secret") || len(st.savedMails) != 0 {
		t.Errorf("%v, saved %v", err, st.savedMails)
	}
}

func TestAPISendBig(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	sent := sender(srv, nil)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	send := func(text string) error {
		_, err := client.SendMail(t.Context(), &apiv1.SendMailRequest{Mailbox: alice, To: []string{"bob@example.net"}, Text: text})
		return err
	}
	if err := send(strings.Repeat("a", 30<<20)); err != nil || len(*sent) != 1 {
		t.Errorf("30 MiB: %v", err)
	}
	if err := send(strings.Repeat("a", 33<<20)); err == nil || len(*sent) != 1 {
		t.Errorf("33 MiB: %v", err)
	}
	// Postfix counts the finished message, where each "ä" has six bytes.
	srv.cfg.MessageSizeLimit = 1500
	if err := send(strings.Repeat("a", 400)); err != nil || len(*sent) != 2 {
		t.Errorf("small: %v", err)
	}
	wantCode(t, send(strings.Repeat("ä", 400)), codes.ResourceExhausted, apiv1.Reason_REASON_MAIL_TOO_LARGE)
	if len(*sent) != 2 || len(st.savedMails) != 2 {
		t.Errorf("sent %d, saved %d", len(*sent), len(st.savedMails))
	}
}

// download returns the parts of an attachment.
func download(ctx context.Context, client apiv1.MailServiceClient, id string) ([][]byte, error) {
	stream, err := client.DownloadAttachment(ctx, &apiv1.DownloadAttachmentRequest{Id: id})
	if err != nil {
		return nil, err
	}
	var parts [][]byte
	for {
		m, err := stream.Recv()
		if err == io.EOF {
			return parts, nil
		}
		if err != nil {
			return parts, err
		}
		parts = append(parts, m.Data)
	}
}

func TestAPIDownload(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	big := make([]byte, 200000)
	for i := range big {
		big[i] = byte(i * i / 7)
	}
	st.files = map[string]string{"big": string(big), "empty": "", "exact": string(big[:128<<10])}
	for id := range st.files {
		st.attachments[alice+":"+id] = true
	}
	st.attachments["bob@example.com:theirs"] = true
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	for id, count := range map[string]int{"big": 4, "empty": 0, "exact": 2, "att1": 1} {
		want, ok := st.files[id]
		if !ok {
			want = "attachment-data"
		}
		parts, err := download(t.Context(), client, id)
		if err != nil || len(parts) != count || string(bytes.Join(parts, nil)) != want {
			t.Errorf("%s: %d parts, %v", id, len(parts), err)
		}
	}
	for _, id := range []string{"unknown", "", "theirs"} {
		_, err := download(t.Context(), client, id)
		wantCode(t, err, codes.NotFound, none)
	}
	st.sealed["att1"] = true
	_, err := download(t.Context(), client, "att1")
	wantCode(t, err, codes.FailedPrecondition, apiv1.Reason_REASON_MAIL_LOCKED)
}

func TestAPIDownloadSlots(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	st.key = new(mailcrypt.AccountKey)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	st.sealed["att1"] = true
	var releases []func()
	for range downloadsPerUser {
		release, ok := srv.downloads.acquire(t.Context(), alice)
		if !ok {
			t.Fatal("no slot")
		}
		releases = append(releases, release)
	}
	srv.downloads.wait = 50 * time.Millisecond
	_, err := download(t.Context(), client, "att1")
	wantCode(t, err, codes.ResourceExhausted, none)
	srv.downloads.wait = time.Minute
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := download(ctx, client, "att1"); err == nil {
		t.Error("downloaded without a slot")
	}
	for _, release := range releases {
		release()
	}
	if parts, err := download(t.Context(), client, "att1"); err != nil || len(parts) != 1 {
		t.Errorf("%d parts, %v", len(parts), err)
	}
	eventually(t, "all slots are free", func() bool {
		srv.downloads.mu.Lock()
		defer srv.downloads.mu.Unlock()
		return len(srv.downloads.users) == 0
	})
}
