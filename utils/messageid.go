package utils

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
)

// maxMessageIDs is for one header: whoever writes a mail could add any number.
const maxMessageIDs = 50

// A line of a mail may have 998 bytes. Other characters than visible ASCII could
// add headers to a reply.
var messageID = regexp.MustCompile(`<[!-;=?-~]{1,900}>`)

// MessageIDs returns the ids in the header Message-ID, In-Reply-To or References,
// with their "<>" and each once. If there are too many, the first one and the
// newest ones stay: they are enough to find the conversation.
func MessageIDs(header string) []string {
	var ids []string
	known := map[string]bool{}
	for _, id := range messageID.FindAllString(header, -1) {
		if !known[id] {
			known[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) > maxMessageIDs {
		ids = slices.Delete(ids, 1, len(ids)-maxMessageIDs+1)
	}
	return ids
}

// JoinMessageIDs returns the form that is stored.
func JoinMessageIDs(ids []string) string {
	return strings.Join(ids, " ")
}

// MessageID returns the id in the header Message-ID. A comment may have "<>" too, so
// one with "@" is preferred, but some programs write ids without it.
func MessageID(header string) string {
	ids := MessageIDs(header)
	for _, id := range ids {
		if strings.Contains(id, "@") {
			return id
		}
	}
	if len(ids) > 0 {
		return ids[0]
	}
	return ""
}

// NewMessageID returns a unique id with the domain of the sender.
func NewMessageID(sender string) string {
	random := make([]byte, 16)
	_, _ = rand.Read(random) // never fails
	_, domain, _ := strings.Cut(sender, "@")
	if domain == "" {
		domain = "localhost"
	}
	return "<" + hex.EncodeToString(random) + "@" + domain + ">"
}
