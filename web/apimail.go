package web

import (
	"context"
	"errors"
	"html"
	"log"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	apiv1 "gostfix/api/gostfix/v1"
	"gostfix/common"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type mailAPI struct {
	apiv1.UnimplementedMailServiceServer
	s *Server
}

// ownMailbox has to be asked by all methods with a mailbox, the storage doesn't
// check it.
func (s *Server) ownMailbox(user, mailbox string) error {
	emails, err := s.storage.GetEmails(user)
	if err != nil {
		return storageError("read the mailboxes", err)
	}
	if user == "" || !slices.Contains(emails, mailbox) {
		return status.Error(codes.NotFound, "There is no such mailbox")
	}
	return nil
}

func mailSummary(m *common.MailMetadata) *apiv1.MailSummary {
	h := m.Mail.GetHeader()
	summary := &apiv1.MailSummary{
		Id:      m.Id,
		Folder:  validText(m.Folder),
		From:    validText(h.GetFrom()),
		Sender:  validText(senderName(h.GetFrom())),
		To:      validText(h.GetTo()),
		Cc:      validText(h.GetCc()),
		Subject: validText(h.GetSubject()),
		Date:    h.GetDate(),
		Read:    m.Read,
		Trash:   m.Trash,
		Spam:    m.Spam,
	}
	for _, a := range m.Mail.GetBody().GetAttachments() {
		summary.Attachments = append(summary.Attachments, &apiv1.Attachment{
			Id: validText(a.Id), FileName: validText(a.FileName), ContentType: validText(a.ContentType),
		})
	}
	return summary
}

func (s *Server) hasFolder(mailbox, folder string) bool {
	return slices.ContainsFunc(s.storage.GetFolders(mailbox), func(f *common.Folder) bool { return f.Name == folder })
}

// folderStat checks the mailbox and the folder.
func (s *Server) folderStat(user, mailbox, folder string) (*common.FolderStat, error) {
	if err := s.ownMailbox(user, mailbox); err != nil {
		return nil, err
	}
	if !s.hasFolder(mailbox, folder) {
		return nil, status.Error(codes.NotFound, "There is no such folder")
	}
	stat, err := s.storage.GetEmailStats(user, mailbox, folder)
	if err != nil {
		return nil, storageError("count the mails", err)
	}
	return stat, nil
}

func (a *mailAPI) GetAccount(ctx context.Context, _ *apiv1.GetAccountRequest) (*apiv1.GetAccountResponse, error) {
	user := callOf(ctx).user
	info, err := a.s.storage.GetUserInfo(user)
	if err != nil {
		return nil, storageError("read the account", err)
	}
	emails, err := a.s.storage.GetEmails(user)
	if err != nil {
		return nil, storageError("read the mailboxes", err)
	}
	receiveOnly, err := a.s.storage.ReceiveOnly(user)
	if err != nil {
		return nil, storageError("read which mailboxes can send", err)
	}
	size := a.s.activeConfig().MessageSizeLimit
	if size <= 0 || size > maxMailBody {
		size = maxMailBody
	}
	return &apiv1.GetAccountResponse{FullName: validText(info.FullName), Mailboxes: emails, MaxMailSize: uint32(size), ReceiveOnly: receiveOnly}, nil
}

func (a *mailAPI) ListFolders(ctx context.Context, request *apiv1.ListFoldersRequest) (*apiv1.ListFoldersResponse, error) {
	user := callOf(ctx).user
	if err := a.s.ownMailbox(user, request.Mailbox); err != nil {
		return nil, err
	}
	answer := &apiv1.ListFoldersResponse{}
	for _, folder := range a.s.storage.GetFolders(request.Mailbox) {
		stat, err := a.s.storage.GetEmailStats(user, request.Mailbox, folder.Name)
		if err != nil {
			return nil, storageError("count the mails", err)
		}
		answer.Folders = append(answer.Folders, &apiv1.FolderStat{Folder: folder.Name, Total: stat.Total, Unread: stat.Unread})
	}
	return answer, nil
}

func (a *mailAPI) GetFolderStat(ctx context.Context, request *apiv1.GetFolderStatRequest) (*apiv1.GetFolderStatResponse, error) {
	stat, err := a.s.folderStat(callOf(ctx).user, request.Mailbox, request.Folder)
	if err != nil {
		return nil, err
	}
	return &apiv1.GetFolderStatResponse{Stat: &apiv1.FolderStat{Folder: request.Folder, Total: stat.Total, Unread: stat.Unread}}, nil
}

// maxSearch is the number of characters in a search.
const maxSearch = 200

func (a *mailAPI) ListMails(ctx context.Context, request *apiv1.ListMailsRequest) (*apiv1.ListMailsResponse, error) {
	// MongoDB refuses a zero in a regular expression, and nobody can type the others.
	words := strings.FieldsFunc(request.Search, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
	if len(words) > 0 {
		return a.searchMails(ctx, request, words)
	}
	user := callOf(ctx).user
	stat, err := a.s.folderStat(user, request.Mailbox, request.Folder)
	if err != nil {
		return nil, err
	}
	// A page after the last one is the last one: mails may have been removed.
	page := min(int64(request.Page), max(0, (int64(stat.Total)-1)/pageSize), math.MaxInt32/pageSize)
	mails, err := a.s.storage.GetMailList(user, request.Mailbox, request.Folder, &common.Frame{Skip: int32(page * pageSize), Limit: pageSize})
	if err != nil {
		return nil, storageError("read the list of mails", err)
	}
	answer := &apiv1.ListMailsResponse{Total: stat.Total, PageSize: pageSize}
	for _, m := range mails {
		answer.Mails = append(answer.Mails, mailSummary(m))
	}
	return answer, nil
}

func (a *mailAPI) searchMails(ctx context.Context, request *apiv1.ListMailsRequest, words []string) (*apiv1.ListMailsResponse, error) {
	user := callOf(ctx).user
	if utf8.RuneCountInString(request.Search) > maxSearch {
		return nil, status.Errorf(codes.InvalidArgument, "Only %d characters can be searched", maxSearch)
	}
	if err := a.s.ownMailbox(user, request.Mailbox); err != nil {
		return nil, err
	}
	if !a.s.hasFolder(request.Mailbox, request.Folder) {
		return nil, status.Error(codes.NotFound, "There is no such folder")
	}
	page := int(min(request.Page, math.MaxInt32/pageSize))
	found, err := a.s.storage.SearchMails(ctx, user, request.Mailbox, request.Folder, request.AllFolders, words, page, pageSize)
	if ctx.Err() != nil { // the user didn't wait for the result
		return nil, status.FromContextError(ctx.Err()).Err()
	}
	if errors.Is(err, common.ErrSearchTooLong) && request.AllFolders {
		return nil, status.Error(codes.DeadlineExceeded, "The search took too long, try it in a single folder")
	}
	if err != nil {
		return nil, storageError("search the mails", err)
	}
	answer := &apiv1.ListMailsResponse{Total: uint32(found.Total), PageSize: pageSize, HeadersOnly: found.HeadersOnly}
	for _, m := range found.Mails {
		answer.Mails = append(answer.Mails, mailSummary(m))
	}
	return answer, nil
}

func (a *mailAPI) GetMail(ctx context.Context, request *apiv1.GetMailRequest) (*apiv1.GetMailResponse, error) {
	user := callOf(ctx).user
	m, err := a.s.storage.ReadMail(user, request.Id, a.s.keys.get(user))
	if errors.Is(err, common.ErrMailLocked) && m != nil {
		return &apiv1.GetMailResponse{Mail: mailSummary(m), Locked: true}, nil
	}
	if err != nil {
		return nil, storageError("read the mail", err)
	}
	if err := a.s.storage.SetRead(user, request.Id, true); err != nil {
		log.Printf("Unable to mark a mail as read: %v", err)
	}
	summary := mailSummary(m)
	summary.Read = true
	body := m.Mail.GetBody()
	text := body.GetPlainText()
	if m.Folder == common.Sent {
		text = html.UnescapeString(text) // they are stored escaped
	}
	own, err := a.s.storage.GetEmails(user)
	if err != nil {
		log.Printf("Unable to read the mailboxes for a reply: %v", err)
		own = []string{m.Email}
	}
	answer := &apiv1.GetMailResponse{Mail: summary, PlainText: validText(text), RichText: validText(body.GetRichText())}
	answer.ReplyTo, answer.ReplyAllCc = replyRecipients(m, own)
	return answer, nil
}

func (a *mailAPI) UpdateMail(ctx context.Context, request *apiv1.UpdateMailRequest) (*apiv1.UpdateMailResponse, error) {
	changes := map[string]any{}
	if request.Read != nil {
		changes["read"] = *request.Read
	}
	if request.Trash != nil {
		changes["trash"] = *request.Trash
	}
	if request.Spam != nil {
		changes["spam"] = *request.Spam
	}
	if len(changes) == 0 {
		return nil, status.Error(codes.InvalidArgument, "There is nothing to change")
	}
	if err := a.s.storage.UpdateMail(callOf(ctx).user, request.Id, &changes); err != nil {
		return nil, storageError("change the mail", err)
	}
	return &apiv1.UpdateMailResponse{}, nil
}

func (a *mailAPI) DeleteMail(ctx context.Context, request *apiv1.DeleteMailRequest) (*apiv1.DeleteMailResponse, error) {
	if err := a.s.storage.DeleteMail(callOf(ctx).user, request.Id); err != nil {
		return nil, storageError("remove the mail", err)
	}
	return &apiv1.DeleteMailResponse{}, nil
}

func (a *mailAPI) GetTrash(ctx context.Context, request *apiv1.GetTrashRequest) (*apiv1.GetTrashResponse, error) {
	user := callOf(ctx).user
	if err := a.s.ownMailbox(user, request.Mailbox); err != nil {
		return nil, err
	}
	total, scope, err := a.s.storage.TrashScope(user, request.Mailbox)
	if err != nil {
		return nil, storageError("read the trash", err)
	}
	return &apiv1.GetTrashResponse{Total: uint32(total), Scope: scope}, nil
}

func (a *mailAPI) EmptyTrash(ctx context.Context, request *apiv1.EmptyTrashRequest) (*apiv1.EmptyTrashResponse, error) {
	user := callOf(ctx).user
	if err := a.s.ownMailbox(user, request.Mailbox); err != nil {
		return nil, err
	}
	result, err := a.s.storage.EmptyTrash(user, request.Mailbox, request.Scope)
	if err != nil {
		err = storageError("empty the trash", err) // also logs it
		if result.Deleted == 0 {
			return nil, err
		}
	}
	// An error has no place for the number of mails that are gone already.
	return &apiv1.EmptyTrashResponse{Deleted: uint32(result.Deleted), Incomplete: err != nil, FilesLeft: uint32(result.FilesLeft)}, nil
}
