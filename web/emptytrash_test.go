package web

import (
	"errors"
	"slices"
	"strings"
	"testing"

	apiv1 "gostfix/api/gostfix/v1"
	"gostfix/common"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestAPIEmptyTrash(t *testing.T) {
	srv, st, _, _, _ := newTestServer(t, false)
	addMailOfBob(st)
	client := apiv1.NewMailServiceClient(aliceClient(t, srv))
	for _, mailbox := range []string{"", "unknown@example.com", "bob@example.com"} {
		_, err := client.EmptyTrash(t.Context(), &apiv1.EmptyTrashRequest{Mailbox: mailbox})
		wantCode(t, err, codes.NotFound, none)
		_, err = client.GetTrash(t.Context(), &apiv1.GetTrashRequest{Mailbox: mailbox})
		wantCode(t, err, codes.NotFound, none)
	}
	if len(st.emptied) != 0 {
		t.Errorf("emptied: %q", st.emptied)
	}

	const mailbox = "alias@example.com"
	st.trashTotal = 120
	trash, err := client.GetTrash(t.Context(), &apiv1.GetTrashRequest{Mailbox: mailbox})
	if err != nil || trash.Total != 120 || trash.Scope != "scope of alice@example.com alias@example.com" {
		t.Errorf("GetTrash = %v, %v", trash, err)
	}
	empty := func() (*apiv1.EmptyTrashResponse, error) {
		return client.EmptyTrash(t.Context(), &apiv1.EmptyTrashRequest{Mailbox: mailbox, Scope: "confirmed"})
	}
	st.trashed = common.EmptiedTrash{Deleted: 120, FilesLeft: 3}
	answer, err := empty()
	if err != nil || answer.Deleted != 120 || answer.FilesLeft != 3 || answer.Incomplete {
		t.Errorf("EmptyTrash = %v, %v", answer, err)
	}
	if want := []string{"alice@example.com alias@example.com confirmed"}; !slices.Equal(st.emptied, want) {
		t.Errorf("emptied: %q, want %q", st.emptied, want)
	}

	st.emptyErr = errors.New("a secret of the server")
	answer, err = empty() // some mails are gone
	if err != nil || answer.Deleted != 120 || answer.FilesLeft != 3 || !answer.Incomplete {
		t.Errorf("EmptyTrash = %v, %v", answer, err)
	}

	st.trashed = common.EmptiedTrash{}
	_, errEmpty := empty()
	_, errGet := client.GetTrash(t.Context(), &apiv1.GetTrashRequest{Mailbox: mailbox})
	for _, err := range []error{errEmpty, errGet} {
		wantCode(t, err, codes.Internal, none)
		if text := status.Convert(err).Message(); strings.Contains(text, "secret") {
			t.Errorf("the page gets %q", text)
		}
	}

	st.emptyErr = common.ErrTrashChanged
	_, err = empty()
	wantCode(t, err, codes.FailedPrecondition, apiv1.Reason_REASON_TRASH_CHANGED)
}
