package web

import (
	"reflect"
	"testing"

	apiv1 "gostfix/api/gostfix/v1"

	"google.golang.org/grpc/codes"
)

func TestAPIAccount(t *testing.T) {
	tests := []struct {
		name  string
		limit int64
		want  uint32
	}{
		{name: "default", limit: 0, want: 32 << 20},
		{name: "custom", limit: 1000, want: 1000},
		{name: "too large", limit: 100 << 20, want: 32 << 20},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, _, _, _, _ := newTestServer(t, false)
			srv.cfg.MessageSizeLimit = tt.limit
			client := apiv1.NewMailServiceClient(aliceClient(t, srv))
			answer, err := client.GetAccount(t.Context(), &apiv1.GetAccountRequest{})
			if err != nil {
				t.Fatalf("GetAccount: %v", err)
			}
			if answer.FullName != "Alice Smith" {
				t.Errorf("FullName = %q, want Alice Smith", answer.FullName)
			}
			wantMailboxes := []string{alice, "alias@example.com"}
			if !reflect.DeepEqual(answer.Mailboxes, wantMailboxes) {
				t.Errorf("Mailboxes = %v, want %v", answer.Mailboxes, wantMailboxes)
			}
			if answer.MaxMailSize != tt.want {
				t.Errorf("MaxMailSize = %d, want %d", answer.MaxMailSize, tt.want)
			}
		})
	}
}

func TestAPIFolders(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t, false)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))

	folders, err := client.ListFolders(t.Context(), &apiv1.ListFoldersRequest{Mailbox: alice})
	if err != nil {
		t.Fatalf("ListFolders: %v", err)
	}
	wantFolders := []string{"Inbox", "Sent", "Trash", "Spam"}
	if len(folders.Folders) != len(wantFolders) {
		t.Fatalf("got %d folders, want %d", len(folders.Folders), len(wantFolders))
	}
	for i, want := range wantFolders {
		folder := folders.Folders[i]
		if folder.Folder != want || folder.Total != 2 || folder.Unread != 1 {
			t.Errorf("folder %d = %+v, want %s with Total 2 and Unread 1", i, folder, want)
		}
	}

	stat, err := client.GetFolderStat(t.Context(), &apiv1.GetFolderStatRequest{Mailbox: alice, Folder: "Inbox"})
	if err != nil {
		t.Fatalf("GetFolderStat: %v", err)
	}
	if stat.Stat == nil {
		t.Fatal("GetFolderStat returned no stat")
	}
	if stat.Stat.Folder != "Inbox" || stat.Stat.Total != 2 || stat.Stat.Unread != 1 {
		t.Errorf("stat = %+v, want Inbox with Total 2 and Unread 1", stat.Stat)
	}

	_, err = client.GetFolderStat(t.Context(), &apiv1.GetFolderStatRequest{Mailbox: alice, Folder: "Nothing"})
	wantCode(t, err, codes.NotFound, apiv1.Reason_REASON_UNSPECIFIED)
}

func TestAPIForeignMailbox(t *testing.T) {
	tests := []struct {
		name    string
		mailbox string
	}{
		{name: "other user", mailbox: "bob@example.com"},
		{name: "empty", mailbox: ""},
		{name: "different case", mailbox: "ALICE@example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, st, _, _, _ := newTestServer(t, false)
			client := apiv1.NewMailServiceClient(aliceClient(t, srv))

			_, err := client.ListFolders(t.Context(), &apiv1.ListFoldersRequest{Mailbox: tt.mailbox})
			wantCode(t, err, codes.NotFound, apiv1.Reason_REASON_UNSPECIFIED)
			_, err = client.GetFolderStat(t.Context(), &apiv1.GetFolderStatRequest{Mailbox: tt.mailbox, Folder: "Inbox"})
			wantCode(t, err, codes.NotFound, apiv1.Reason_REASON_UNSPECIFIED)
			_, err = client.ListMails(t.Context(), &apiv1.ListMailsRequest{Mailbox: tt.mailbox, Folder: "Inbox"})
			wantCode(t, err, codes.NotFound, apiv1.Reason_REASON_UNSPECIFIED)
			if st.frame != nil {
				t.Error("a foreign mailbox must not reach the mail list")
			}
		})
	}
}

func TestAPIListMails(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	st.mails["m2"].Mail.Header.From, st.mails["m2"].Mail.Header.Date = "Bob Jones <bob@example.com>", 1700000000
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	answer, err := client.ListMails(t.Context(), &apiv1.ListMailsRequest{Mailbox: alice, Folder: "Inbox", Page: 0})
	if err != nil {
		t.Fatalf("ListMails: %v", err)
	}
	if answer.Total != 2 || answer.PageSize != 50 || len(answer.Mails) != 2 {
		t.Fatalf("ListMails returned Total %d, PageSize %d, and %d mails; want 2, 50, and 2", answer.Total, answer.PageSize, len(answer.Mails))
	}
	mails := make(map[string]*apiv1.MailSummary, len(answer.Mails))
	for _, mail := range answer.Mails {
		mails[mail.Id] = mail
	}
	m1 := mails["m1"]
	if m1 == nil {
		t.Fatal("m1 is missing")
	}
	if m1.Subject != "Hello" || m1.From != "bob@example.com" || m1.Sender != "bob@example.com" || m1.To != alice || m1.Read {
		t.Errorf("m1 = %+v, want Hello from bob@example.com to alice and unread", m1)
	}
	m2 := mails["m2"]
	if m2 == nil {
		t.Fatal("m2 is missing")
	}
	if !m2.Read || m2.From != "Bob Jones <bob@example.com>" || m2.Sender != "Bob Jones" || m2.Date != 1700000000 {
		t.Errorf("m2 = %+v", m2)
	}
	if st.frame == nil {
		t.Fatal("ListMails did not pass a frame to storage")
	}
	if st.frame.Limit != 50 || st.frame.Skip != 0 {
		t.Errorf("frame = %+v, want Limit 50 and Skip 0", st.frame)
	}
}

func TestAPIListMailsPages(t *testing.T) {
	tests := []struct {
		name  string
		total uint32
		page  uint32
		skip  int32
	}{
		{name: "short list", total: 2, page: 7, skip: 0},
		{name: "page after last", total: 120, page: 7, skip: 100},
		{name: "last page", total: 120, page: 2, skip: 100},
		{name: "second page", total: 120, page: 1, skip: 50},
		{name: "empty list", total: 0, page: 3, skip: 0},
		{name: "exact last page", total: 100, page: 2, skip: 50},
		{name: "more mails than int32", total: 4294967295, page: 50000000, skip: 2147483600},
		{name: "maximum page", total: 120, page: 4294967295, skip: 100},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, st, _, _, _ := newTestServer(t, false)
			total := tt.total
			st.total = &total
			client := apiv1.NewMailServiceClient(aliceClient(t, srv))
			_, err := client.ListMails(t.Context(), &apiv1.ListMailsRequest{Mailbox: alice, Folder: "Inbox", Page: tt.page})
			if err != nil {
				t.Fatalf("ListMails: %v", err)
			}
			if st.frame == nil {
				t.Fatal("ListMails did not pass a frame to storage")
			}
			if st.frame.Skip != tt.skip {
				t.Errorf("frame Skip = %d, want %d", st.frame.Skip, tt.skip)
			}
		})
	}
}

func TestAPIListMailsUnknownFolder(t *testing.T) {
	for _, folder := range []string{"Nothing", ""} {
		t.Run(folder, func(t *testing.T) {
			srv, st, _, _, _ := newTestServer(t, false)
			client := apiv1.NewMailServiceClient(aliceClient(t, srv))
			_, err := client.ListMails(t.Context(), &apiv1.ListMailsRequest{Mailbox: alice, Folder: folder})
			wantCode(t, err, codes.NotFound, apiv1.Reason_REASON_UNSPECIFIED)
			if st.frame != nil {
				t.Error("an unknown folder must not reach the mail list")
			}
		})
	}
}
