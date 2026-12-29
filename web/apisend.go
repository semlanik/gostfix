package web

import (
	"context"
	"errors"
	"html"
	"io"
	"log"
	"slices"
	"strings"
	"time"

	apiv1 "gostfix/api/gostfix/v1"
	"gostfix/common"
	"gostfix/utils"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// downloadPart is the size of the messages with an attachment.
const downloadPart = 64 << 10

func (a *mailAPI) SendMail(ctx context.Context, request *apiv1.SendMailRequest) (*apiv1.SendMailResponse, error) {
	call := callOf(ctx)
	if err := a.s.ownMailbox(call.user, request.Mailbox); err != nil {
		return nil, err
	}
	// Postfix would refuse it too, but not at port 25, see smtpAddresses.
	receiveOnly, err := a.s.storage.ReceiveOnly(call.user)
	if err != nil {
		return nil, storageError("read which mailboxes can send", err)
	}
	if slices.Contains(receiveOnly, request.Mailbox) {
		return nil, apiError(codes.PermissionDenied, apiv1.Reason_REASON_SENDING_OFF, "Sending is turned off for this address. You can turn it on in the settings.")
	}
	mail := outgoingMail{From: request.Mailbox, Subject: request.Subject, Text: request.Text, Date: time.Now()}
	for _, list := range []struct {
		from []string
		to   *[]string
	}{{request.To, &mail.To}, {request.Cc, &mail.Cc}, {request.Bcc, &mail.Bcc}} {
		for _, entry := range list.from {
			addresses, err := parseRecipients(entry)
			if err != nil {
				return nil, status.Error(codes.InvalidArgument, err.Error())
			}
			*list.to = append(*list.to, addresses...)
		}
	}
	if request.ReplyToId != "" {
		var err error
		if mail.InReplyTo, mail.References, err = a.s.conversation(call.user, request.ReplyToId); err != nil {
			return nil, err
		}
	}
	if err := a.s.sendMail(call.user, call.token, mail); err != nil {
		return nil, err
	}
	return &apiv1.SendMailResponse{}, nil
}

func (s *Server) sendMail(user, token string, mail outgoingMail) error {
	if len(mail.recipients()) == 0 {
		return status.Error(codes.InvalidArgument, "There is no recipient")
	}
	mail.MessageID = utils.NewMessageID(mail.From)
	message, err := s.templater.ExecuteMail(mail)
	if err != nil {
		log.Printf("Unable to write the mail: %v", err)
		return internalError
	}
	config := s.activeConfig()
	// Postfix would refuse it too, but without telling the user why.
	if limit := config.MessageSizeLimit; limit > 0 && int64(len(message)) > int64(limit) {
		return apiError(codes.ResourceExhausted, apiv1.Reason_REASON_MAIL_TOO_LARGE, "The mail is larger than the server allows")
	}
	send := s.mailSender
	if send == nil {
		send = defaultSendMail
	}
	if err := send(config.MyDomain, user, token, mail.From, mail.recipients(), message); err != nil {
		log.Printf("Send mail failed: %v", err)
		return internalError
	}
	// It is sent: with an error the user would send it again.
	if err := s.storage.SaveMail(mail.From, common.Sent, &common.Mail{
		Header: &common.MailHeader{
			From:    mail.From,
			To:      strings.Join(mail.To, ", "),
			Cc:      strings.Join(mail.Cc, ", "),
			Bcc:     strings.Join(mail.Bcc, ", "),
			Date:    mail.Date.Unix(),
			Subject: mail.Subject,

			MessageId:  mail.MessageID,
			InReplyTo:  utils.JoinMessageIDs(mail.InReplyTo),
			References: utils.JoinMessageIDs(mail.References),
		},
		// Escaped as in all older sent mails, see GetMail.
		Body: &common.MailBody{PlainText: html.EscapeString(mail.Text)},
	}, true); err != nil {
		log.Printf("The mail was sent, but isn't in %s: %v", common.Sent, err)
	}
	return nil
}

func (a *mailAPI) DownloadAttachment(request *apiv1.DownloadAttachmentRequest, stream grpc.ServerStreamingServer[apiv1.DownloadAttachmentResponse]) error {
	ctx := stream.Context()
	user := callOf(ctx).user
	file, err := a.s.storage.OpenAttachment(user, request.Id, a.s.keys.get(user))
	if err != nil {
		return storageError("open the attachment", err)
	}
	defer file.Close()
	if file.Sealed {
		wait, cancel := context.WithTimeout(ctx, a.s.downloads.wait)
		defer cancel()
		release, ok := a.s.downloads.acquire(wait, user)
		if !ok {
			return status.Error(codes.ResourceExhausted, "Too many downloads, try again later")
		}
		defer release()
	}
	if err := file.Load(); err != nil {
		return storageError("read the attachment", err)
	}
	for {
		data := make([]byte, downloadPart) // Send may keep it
		n, err := io.ReadFull(file, data)
		if n > 0 {
			if err := stream.Send(&apiv1.DownloadAttachmentResponse{Data: data[:n]}); err != nil {
				return err
			}
		}
		if err == io.EOF || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil
		}
		if err != nil {
			return storageError("read the attachment", err)
		}
	}
}
