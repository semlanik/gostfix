package web

import (
	"errors"
	"io"
	"mime"
	"net/mail"
	"slices"
	"strings"

	"gostfix/common"
	"gostfix/utils"
)

// anyCharset accepts names in every charset, only the addresses are needed.
var anyCharset = mail.AddressParser{WordDecoder: &mime.WordDecoder{
	CharsetReader: func(_ string, input io.Reader) (io.Reader, error) { return input, nil },
}}

// headerAddresses returns the addresses in a stored header that a mail can be sent
// to, each once and without names.
func headerAddresses(header string) []string {
	var found []string
	if list, err := anyCharset.ParseList(header); err == nil {
		for _, address := range list {
			found = append(found, address.Address)
		}
	} else {
		// Names are stored decoded, so they may have commas without quotes.
		for _, part := range strings.Split(header, ",") {
			found = append(found, partAddress(part))
		}
	}
	var valid []string
	for _, address := range found {
		// SendMail would refuse the others.
		if usable, err := parseRecipients(address); err == nil && len(usable) == 1 {
			valid = append(valid, usable[0])
		}
	}
	return withoutAddresses(valid, nil)
}

func partAddress(part string) string {
	if address, err := anyCharset.Parse(part); err == nil {
		return address.Address
	}
	if i := strings.LastIndex(part, "<"); i >= 0 {
		part, _, _ = strings.Cut(part[i+1:], ">")
	}
	return part
}

// withoutAddresses also removes repeated addresses. Upper and lower case are the same.
func withoutAddresses(addresses, unwanted []string) []string {
	known := map[string]bool{}
	for _, address := range unwanted {
		known[strings.ToLower(address)] = true
	}
	var left []string
	for _, address := range addresses {
		if key := strings.ToLower(address); !known[key] {
			known[key] = true
			left = append(left, address)
		}
	}
	return left
}

// replyRecipients returns who gets a reply to m, and who else gets one to all. own
// are the mailboxes of the user.
func replyRecipients(m *common.MailMetadata, own []string) (to, cc []string) {
	h := m.Mail.GetHeader()
	if m.Folder == common.Sent { // the user continues, and doesn't answer themselves
		to = headerAddresses(h.GetTo())
		return to, withoutAddresses(headerAddresses(h.GetCc()), slices.Concat(own, to))
	}
	if to = headerAddresses(h.GetReplyTo()); len(to) == 0 {
		to = headerAddresses(h.GetFrom())
	}
	others := slices.Concat(headerAddresses(h.GetTo()), headerAddresses(h.GetCc()))
	return to, withoutAddresses(others, slices.Concat(own, to))
}

// conversation returns the ids for the headers In-Reply-To and References of a reply
// to the mail, as in RFC 5322. There are none if the mail is gone, or if it is from
// the time before they were stored: the reply is more important than the link.
func (s *Server) conversation(user, id string) (inReplyTo, references []string, err error) {
	// The headers aren't encrypted, so it needs no key.
	m, err := s.storage.ReadMail(user, id, nil)
	if errors.Is(err, common.ErrMailNotFound) {
		return nil, nil, nil
	}
	// With a mail the error is only about its key.
	if m == nil {
		return nil, nil, storageError("read the answered mail", err)
	}
	h := m.Mail.GetHeader()
	inReplyTo = utils.MessageIDs(h.GetMessageId())
	if len(inReplyTo) == 0 {
		return nil, nil, nil
	}
	before := utils.MessageIDs(h.GetReferences())
	if len(before) == 0 {
		if parents := utils.MessageIDs(h.GetInReplyTo()); len(parents) == 1 {
			before = parents
		}
	}
	before = slices.DeleteFunc(before, func(known string) bool { return known == inReplyTo[0] })
	return inReplyTo, utils.MessageIDs(utils.JoinMessageIDs(append(before, inReplyTo...))), nil
}
