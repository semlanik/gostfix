package web

import (
	"slices"
	"strings"
	"testing"

	apiv1 "gostfix/api/gostfix/v1"
	"gostfix/common"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestAPISearch(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	st.found = &common.FoundMails{Mails: []*common.MailMetadata{st.mails["m2"]}, Total: 51, HeadersOnly: true}
	answer, err := client.ListMails(t.Context(), &apiv1.ListMailsRequest{Mailbox: alice, Folder: "Trash", Page: 1, Search: " Anna\t \x00invoice\n", AllFolders: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(answer.Mails) != 1 || answer.Mails[0].Id != "m2" || answer.Total != 51 || answer.PageSize != 50 || !answer.HeadersOnly {
		t.Errorf("answer = %+v", answer)
	}
	if want := (fakeSearch{alice, alice, "Trash", true, []string{"Anna", "invoice"}, 1, 50}); st.search == nil || st.search.user != want.user ||
		st.search.email != want.email || st.search.folder != want.folder || !st.search.all || !slices.Equal(st.search.words, want.words) ||
		st.search.page != want.page || st.search.size != want.size {
		t.Errorf("search = %+v, want %+v", st.search, want)
	}
}

func TestAPISearchWithoutWords(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	answer, err := client.ListMails(t.Context(), &apiv1.ListMailsRequest{Mailbox: alice, Folder: "Inbox", Search: " \n", AllFolders: true})
	if err != nil || len(answer.Mails) != 2 || answer.HeadersOnly || st.search != nil {
		t.Errorf("answer = %+v, %v, search %+v", answer, err, st.search)
	}
}

func TestAPISearchTooLong(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	st.searchErr = common.ErrSearchTooLong
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	for all, want := range map[bool]string{false: "The search took too long", true: "The search took too long, try it in a single folder"} {
		_, err := client.ListMails(t.Context(), &apiv1.ListMailsRequest{Mailbox: alice, Folder: "Inbox", Search: "x", AllFolders: all})
		if status.Convert(err).Message() != want {
			t.Errorf("all folders: %v: %v, want %s", all, err, want)
		}
		wantCode(t, err, codes.DeadlineExceeded, apiv1.Reason_REASON_UNSPECIFIED)
	}
}

func TestAPISearchRefused(t *testing.T) {
	for _, tt := range []struct {
		name, mailbox, folder, search string
		all                           bool
		err                           error
		code                          codes.Code
	}{
		{"foreign mailbox", "bob@example.com", "Inbox", "x", false, nil, codes.NotFound},
		{"unknown folder", alice, "Nothing", "x", false, nil, codes.NotFound},
		{"unknown folder, all folders", alice, "Nothing", "x", true, nil, codes.NotFound},
		{"too long", alice, "Inbox", strings.Repeat("я", 201), false, nil, codes.InvalidArgument},
		{"slow", alice, "Inbox", strings.Repeat("я", 200), false, common.ErrSearchTooLong, codes.DeadlineExceeded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv, st, _, _, _ := newTestServer(t, false)
			st.searchErr = tt.err
			client := apiv1.NewMailServiceClient(aliceClient(t, srv))
			_, err := client.ListMails(t.Context(), &apiv1.ListMailsRequest{Mailbox: tt.mailbox, Folder: tt.folder, Search: tt.search, AllFolders: tt.all})
			wantCode(t, err, tt.code, apiv1.Reason_REASON_UNSPECIFIED)
			if (st.search != nil) != (tt.err != nil) {
				t.Errorf("search = %+v", st.search)
			}
		})
	}
}
