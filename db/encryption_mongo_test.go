package db

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gostfix/common"
	"gostfix/delivery"
	"gostfix/mailcrypt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

const (
	cryptUser     = "carol@example.com" // not one of mongoStorage
	cryptMailbox  = "private@example.com"
	cryptPassword = "first password"
	// These are looked for in everything that is stored.
	secretText = "SECRET-TEXT"
	secretHTML = "SECRET-HTML"
	secretFile = "SECRET-FILE"
)

type cryptTest struct {
	*testing.T
	s     *Storage
	inbox *delivery.Inbox
	dir   string
	stop  func() // ends the conversions like a stopped server
}

func newCryptTest(t *testing.T, opts ...StorageOption) *cryptTest {
	database := mongoStorage(t, nil, func(bson.Raw) {}).db
	c := &cryptTest{T: t, dir: t.TempDir()}
	c.start(database, opts...)
	if err := c.s.AddUser(cryptUser, cryptPassword, "Alice"); err != nil {
		t.Fatal(err)
	}
	if err := c.s.AddEmail(cryptUser, cryptMailbox); err != nil {
		t.Fatal(err)
	}
	return c
}

// start is also a restart: the new storage knows no keys.
func (c *cryptTest) start(database *mongo.Database, opts ...StorageOption) {
	if c.stop != nil {
		c.stop()
	}
	c.s = NewStorageForTesting(database, append(opts, WithAttachmentsPath(c.dir))...)
	var err error
	if c.inbox, err = delivery.NewInbox(c.s, c.dir, ""); err != nil {
		c.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s := c.s
	go func() { defer close(done); s.RunConversions(ctx) }()
	c.stop = sync.OnceFunc(func() { cancel(); <-done })
	c.Cleanup(c.stop)
}

func rawMail(n any) []byte {
	return fmt.Appendf(nil, "From: bob@example.net\r\nTo: x\r\nSubject: Subject %v\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n"+
		"--b\r\nContent-Type: text/plain\r\n\r\n%s %v\r\n--b\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename=a.txt\r\n\r\n%s %v\r\n"+
		"--b\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename=b.txt\r\n\r\n%s second %v\r\n"+
		"--b\r\nContent-Type: text/html\r\n\r\n<p>%s %v</p>\r\n--b--\r\n", n, secretText, n, secretFile, n, secretFile, n, secretHTML, n)
}

func (c *cryptTest) deliver(email string, n any) {
	c.Helper()
	if stored, err := c.inbox.Deliver(context.Background(), rawMail(n), delivery.Envelope{Recipient: email}); err != nil || !stored {
		c.Fatalf("Deliver = %v, %v", stored, err)
	}
}

func (c *cryptTest) set(email string, on bool) (string, *mailcrypt.AccountKey) {
	c.Helper()
	recovery, key, err := c.s.SetEncryption(cryptUser, cryptPassword, email, on)
	if err != nil {
		c.Fatalf("SetEncryption(%v): %v", on, err)
	}
	return recovery, key
}

func (c *cryptTest) state(email string) common.MailboxEncryption {
	c.Helper()
	states, err := c.s.Encryption(cryptUser)
	if err != nil {
		c.Fatal(err)
	}
	i := slices.IndexFunc(states, func(m common.MailboxEncryption) bool { return m.Email == email })
	if i < 0 {
		c.Fatalf("no state of %s", email)
	}
	return states[i]
}

func (c *cryptTest) wait(email string, done func(common.MailboxEncryption) bool) common.MailboxEncryption {
	c.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		state := c.state(email)
		if done(state) {
			return state
		}
		if time.Now().After(deadline) {
			c.Fatalf("state is still %+v", state)
		}
	}
}

func (c *cryptTest) waitFor(email, state string) {
	c.Helper()
	c.wait(email, func(m common.MailboxEncryption) bool { return m.State == state && m.Remaining == 0 })
}

type storedDoc struct {
	ID     bson.ObjectID `bson:"_id"`
	Mail   *common.Mail
	Sealed *sealedTexts
}

func (c *cryptTest) mails(email string) []storedDoc {
	c.Helper()
	cur, err := c.s.db.Collection(qualifiedMailCollection(cryptUser)).Find(context.Background(), bson.M{"email": email})
	if err != nil {
		c.Fatal(err)
	}
	var docs []storedDoc
	if err := cur.All(context.Background(), &docs); err != nil {
		c.Fatal(err)
	}
	return docs
}

// checkReadable reads all mails with their attachments.
func (c *cryptTest) checkReadable(email string, count int, key *mailcrypt.AccountKey) {
	c.Helper()
	docs := c.mails(email)
	if len(docs) != count {
		c.Errorf("%d mails, want %d", len(docs), count)
	}
	for _, d := range docs {
		m, err := c.s.ReadMail(cryptUser, d.ID.Hex(), key)
		if err != nil {
			c.Errorf("ReadMail: %v", err)
			continue
		}
		n := strings.TrimPrefix(m.Mail.Header.Subject, "Subject ")
		if got := strings.TrimSpace(m.Mail.Body.PlainText); got != secretText+" "+n {
			c.Errorf("mail %s has the text %q", n, got)
		}
		if !strings.Contains(m.Mail.Body.RichText, secretHTML+" "+n+"<") {
			c.Errorf("mail %s has the HTML %q", n, m.Mail.Body.RichText)
		}
		want := []string{secretFile + " " + n, secretFile + " second " + n}
		if len(m.Mail.Body.Attachments) != len(want) {
			c.Errorf("mail %s has %d attachments", n, len(m.Mail.Body.Attachments))
			continue
		}
		for i, a := range m.Mail.Body.Attachments {
			file, err := c.s.OpenAttachment(cryptUser, a.Id, key)
			if err != nil {
				c.Errorf("OpenAttachment: %v", err)
				continue
			}
			if file.Sealed {
				if data, err := io.ReadAll(file); err == nil || len(data) > 0 {
					c.Errorf("encrypted data can be read: %q, %v", data, err)
				}
			}
			if err := file.Load(); err != nil {
				c.Errorf("Load: %v", err)
			}
			content, err := io.ReadAll(file)
			_ = file.Close()
			if err != nil || strings.TrimSpace(string(content)) != want[i] || file.Sealed != (d.Sealed != nil) {
				c.Errorf("attachment %d of mail %s = %q, sealed %v, %v", i, n, content, file.Sealed, err)
			}
		}
	}
}

// checkStored looks at everything on the disk: only files that belong to a mail,
// each in one form, and no secrets of encrypted mails.
func (c *cryptTest) checkStored() {
	c.Helper()
	want := map[string]bool{}
	for _, email := range []string{cryptUser, cryptMailbox} {
		for _, d := range c.mails(email) {
			raw, _ := bson.Marshal(d)
			if readable := bytes.Contains(raw, []byte(secretText)); readable == (d.Sealed != nil) {
				c.Errorf("mail %s: sealed %v, readable %v", d.Mail.Header.Subject, d.Sealed != nil, readable)
			}
			if d.Sealed != nil && bytes.Contains(raw, []byte(secretHTML)) {
				c.Errorf("mail %s: the HTML is readable", d.Mail.Header.Subject)
			}
			for _, a := range d.Mail.Body.Attachments {
				want[mailcrypt.FileName(a.Id, d.Sealed != nil)] = d.Sealed != nil
			}
		}
	}
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		c.Fatal(err)
	}
	for _, entry := range entries {
		sealed, ok := want[entry.Name()]
		if !ok {
			c.Errorf("the file %s belongs to no mail", entry.Name())
			continue
		}
		delete(want, entry.Name())
		content, err := os.ReadFile(filepath.Join(c.dir, entry.Name()))
		if err != nil || bytes.Contains(content, []byte(secretFile)) == sealed {
			c.Errorf("%s: sealed %v, content %.40q, %v", entry.Name(), sealed, content, err)
		}
	}
	for name := range want {
		c.Errorf("the file %s is missing", name)
	}
}

func TestEncryptedMailbox(t *testing.T) {
	t.Parallel()
	c := newCryptTest(t)
	for n := range 5 {
		c.deliver(cryptMailbox, n)
		c.deliver(cryptUser, n)
	}
	if recovery, _ := c.set(cryptMailbox, false); recovery != "" {
		t.Error("turning off what is off made a key")
	}
	recovery, key := c.set(cryptMailbox, true)
	if recovery == "" || key == nil {
		t.Fatal("no recovery key")
	}
	c.deliver(cryptMailbox, "new")
	if err := c.s.SaveMail(cryptMailbox, common.Sent, &common.Mail{Header: &common.MailHeader{Subject: "sent"}, Body: &common.MailBody{PlainText: secretText, RichText: secretHTML}}, true); err != nil {
		t.Fatal(err)
	}
	c.waitFor(cryptMailbox, common.EncryptionOn)
	c.checkStored()
	if got := c.state(cryptUser); got.State != common.EncryptionOff || got.Total != 5 {
		t.Errorf("the other mailbox: %+v", got)
	}
	c.checkReadable(cryptUser, 5, nil)
	for _, d := range c.mails(cryptMailbox) {
		if d.Sealed == nil {
			t.Errorf("%s is readable", d.Mail.Header.Subject)
		}
		for name, key := range map[string]*mailcrypt.AccountKey{"no key": nil, "another key": mailcrypt.NewAccountKey()} {
			m, err := c.s.ReadMail(cryptUser, d.ID.Hex(), key)
			if !errors.Is(err, common.ErrMailLocked) || m == nil || m.Mail.Header.Subject == "" || m.Mail.Body.PlainText != "" {
				t.Errorf("%s: %+v, %v", name, m, err)
			}
			if len(d.Mail.Body.Attachments) > 0 {
				if _, err := c.s.OpenAttachment(cryptUser, d.Mail.Body.Attachments[0].Id, key); !errors.Is(err, common.ErrMailLocked) {
					t.Errorf("%s: attachment: %v", name, err)
				}
			}
		}
	}
	list, err := c.s.GetMailList(cryptUser, cryptMailbox, common.Inbox, nil)
	if err != nil || len(list) != 6 || len(list[0].Mail.Body.Attachments) != 2 || list[0].Mail.Body.Attachments[0].FileName != "a.txt" {
		t.Errorf("list: %v, %v", list, err)
	}

	// The second mailbox uses the same account key.
	if again, _ := c.set(cryptUser, true); again != "" {
		t.Error("a second recovery key")
	}
	c.waitFor(cryptUser, common.EncryptionOn)
	c.checkStored()
	c.checkReadable(cryptUser, 5, key)

	sent := slices.IndexFunc(c.mails(cryptMailbox), func(d storedDoc) bool { return d.Mail.Header.Subject == "sent" })
	if m, err := c.s.ReadMail(cryptUser, c.mails(cryptMailbox)[sent].ID.Hex(), key); err != nil || m.Mail.Body.PlainText != secretText || m.Mail.Body.RichText != secretHTML {
		t.Errorf("sent mail: %v", err)
	}
	if err := c.remove(c.mails(cryptMailbox)[sent].ID.Hex()); err != nil {
		t.Fatal(err)
	}
	c.checkReadable(cryptMailbox, 6, key)
	if err := c.remove(c.mails(cryptMailbox)[0].ID.Hex()); err != nil {
		t.Fatal(err)
	}
	c.checkStored()

	c.set(cryptMailbox, false)
	c.deliver(cryptMailbox, "after")
	c.waitFor(cryptMailbox, common.EncryptionOff)
	c.checkStored()
	c.checkReadable(cryptMailbox, 6, nil)
	if a, err := c.s.account(context.Background(), cryptUser); err != nil || a.Keys == nil || len(a.Keys.Mailboxes) != 1 {
		t.Errorf("keys: %+v, %v", a.Keys, err)
	}
	if err := c.s.RemoveEmails(cryptUser, []string{cryptUser}); err != nil {
		t.Fatal(err)
	}
	if a, err := c.s.account(context.Background(), cryptUser); err != nil || a.Keys != nil {
		t.Errorf("keys without a mailbox: %+v, %v", a.Keys, err)
	}
	c.checkStored()
}

func (c *cryptTest) files() map[string][]byte {
	c.Helper()
	files := map[string][]byte{}
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		c.Fatal(err)
	}
	for _, e := range entries {
		if files[e.Name()], err = os.ReadFile(filepath.Join(c.dir, e.Name())); err != nil {
			c.Fatal(err)
		}
	}
	return files
}

// TestInterruptedConversion puts database and files into every state that a
// crash can leave, and starts again.
func TestInterruptedConversion(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{true, false} {
		for _, step := range []string{"half a file", "one file", "all files", "updated", "one removed"} {
			t.Run(fmt.Sprintf("on %v, %s", on, step), func(t *testing.T) {
				t.Parallel()
				c := newCryptTest(t)
				users, mails := c.s.usersCollection, c.s.db.Collection(qualifiedMailCollection(cryptUser))
				document := func(collection *mongo.Collection, filter bson.M) bson.M {
					t.Helper()
					var d bson.M
					if err := collection.FindOne(context.Background(), filter).Decode(&d); err != nil {
						t.Fatal(err)
					}
					return d
				}
				c.deliver(cryptMailbox, 1)
				c.deliver(cryptMailbox, 2)
				id, secondID := bson.M{"_id": c.mails(cryptMailbox)[0].ID}, c.mails(cryptMailbox)[1].ID
				c.set(cryptMailbox, true)
				c.waitFor(cryptMailbox, common.EncryptionOn)
				if !on {
					// Without mails to convert the state would go at once.
					c.stop()
					c.set(cryptMailbox, false)
				}
				c.stop()
				if on {
					if _, err := users.UpdateOne(context.Background(), bson.M{"user": cryptUser}, bson.M{"$set": bson.M{"keys.mailboxes.0.state": common.EncryptionSealing}}); err != nil {
						t.Fatal(err)
					}
				}
				secondOld := document(mails, bson.M{"_id": secondID})
				sealedDoc, sealedFiles, user := document(mails, id), c.files(), document(users, bson.M{"user": cryptUser})

				// The readable form of the first mail, made by the program itself.
				key, err := c.s.OpenKeys(cryptUser, cryptPassword)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := users.UpdateOne(context.Background(), bson.M{"user": cryptUser}, bson.M{"$set": bson.M{"keys.mailboxes.0.state": common.EncryptionOpening}}); err != nil {
					t.Fatal(err)
				}
				if err := c.s.convertUser(context.Background(), cryptUser, key); err != nil {
					t.Fatal(err)
				}
				readableDoc, readableFiles := document(mails, id), c.files()
				if on {
					secondOld = document(mails, bson.M{"_id": secondID})
				}
				if _, err := users.ReplaceOne(context.Background(), bson.M{"user": cryptUser}, user); err != nil {
					t.Fatal(err)
				}

				// The first mail is in the middle, the second one in the old form.
				oldDoc, newDoc, oldFiles, newFiles := readableDoc, sealedDoc, readableFiles, sealedFiles
				if !on {
					oldDoc, newDoc, oldFiles, newFiles = sealedDoc, readableDoc, sealedFiles, readableFiles
				}
				current := map[string][]byte{}
				maps.Copy(current, oldFiles)
				var ids []string
				for _, a := range c.mails(cryptMailbox)[0].Mail.Body.Attachments {
					ids = append(ids, a.Id)
				}
				name := func(i int, isNew bool) string { return mailcrypt.FileName(ids[i], on == isNew) }
				doc := oldDoc
				switch step {
				case "half a file":
					current[name(0, true)+".tmp"] = newFiles[name(0, true)][:5]
				case "one file":
					current[name(0, true)] = newFiles[name(0, true)]
				case "one removed":
					delete(current, name(0, false))
					fallthrough
				case "updated":
					doc = newDoc
					fallthrough
				case "all files":
					current[name(0, true)], current[name(1, true)] = newFiles[name(0, true)], newFiles[name(1, true)]
				}
				for file := range c.files() {
					if err := os.Remove(filepath.Join(c.dir, file)); err != nil {
						t.Fatal(err)
					}
				}
				for file, content := range current {
					if err := os.WriteFile(filepath.Join(c.dir, file), content, 0600); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := mails.ReplaceOne(context.Background(), id, doc); err != nil {
					t.Fatal(err)
				}
				if _, err := mails.ReplaceOne(context.Background(), bson.M{"_id": secondID}, secondOld); err != nil {
					t.Fatal(err)
				}

				c.start(c.s.db)
				if !on {
					c.wait(cryptMailbox, func(m common.MailboxEncryption) bool { return m.Waiting || m.State == common.EncryptionOff })
					c.s.ResumeConversions(cryptUser, key)
					c.waitFor(cryptMailbox, common.EncryptionOff)
				} else {
					c.waitFor(cryptMailbox, common.EncryptionOn)
				}
				c.checkStored()
				c.checkReadable(cryptMailbox, 2, key)
			})
		}
	}
}

// TestSwitchDuringDelivery: every mail arrives, whatever the user does.
func TestSwitchDuringDelivery(t *testing.T) {
	t.Parallel()
	c := newCryptTest(t)
	const senders, each = 4, 25
	var wg sync.WaitGroup
	for sender := range senders {
		wg.Go(func() {
			for n := range each {
				raw := rawMail(fmt.Sprintf("%d-%d", sender, n))
				for {
					_, err := c.inbox.Deliver(context.Background(), raw, delivery.Envelope{Recipient: cryptMailbox})
					if err == nil {
						break
					}
					if !errors.Is(err, common.ErrKeyChanged) {
						t.Errorf("Deliver: %v", err)
						return
					}
				}
			}
		})
	}
	delivered := make(chan struct{})
	go func() { wg.Wait(); close(delivered) }()
	on := false
	for running := true; running; {
		select {
		case <-delivered:
			running = false
		case <-time.After(20 * time.Millisecond):
			on = !on
			c.set(cryptMailbox, on)
		}
	}
	_, key := c.set(cryptMailbox, true)
	c.waitFor(cryptMailbox, common.EncryptionOn)
	c.checkStored()
	c.checkReadable(cryptMailbox, senders*each, key)
	c.set(cryptMailbox, false)
	c.waitFor(cryptMailbox, common.EncryptionOff)
	c.checkStored()
	c.checkReadable(cryptMailbox, senders*each, nil)
}

func TestPasswordsAndRecovery(t *testing.T) {
	t.Parallel()
	c := newCryptTest(t)
	c.deliver(cryptMailbox, 1)
	recovery, key := c.set(cryptMailbox, true)
	c.waitFor(cryptMailbox, common.EncryptionOn)
	keys := func(password string) error { _, err := c.s.OpenKeys(cryptUser, password); return err }
	expect := func(what string, err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", what, err, want)
		}
	}

	_, _, err := c.s.SetEncryption(cryptUser, "wrong", cryptUser, true)
	expect("wrong password", err, common.ErrWrongPassword)
	_, _, err = c.s.SetEncryption(cryptUser, cryptPassword, "bob@example.com", true)
	expect("foreign mailbox", err, common.ErrUnknownMailbox)

	expect("wrong old password", c.s.ChangeUser(cryptUser, "wrong", "second", ""), common.ErrWrongPassword)
	expect("name only", c.s.ChangeUser(cryptUser, cryptPassword, "", "Alice B"), nil)
	expect("keys", keys(cryptPassword), nil)
	if err := c.s.ChangeUser(cryptUser, cryptPassword, strings.Repeat("x", 73), ""); err == nil {
		t.Error("a password that is too long was ignored")
	}
	expect("change", c.s.ChangeUser(cryptUser, cryptPassword, "second", ""), nil)
	expect("old password", keys(cryptPassword), common.ErrKeysLocked)
	expect("new password", keys("second"), nil)
	c.checkReadable(cryptMailbox, 1, key)

	expect("the same without the old one", c.s.UpdateUser(cryptUser, "second", "Alice C"), nil)
	expect("another without the old one", c.s.UpdateUser(cryptUser, "third", ""), common.ErrKeysLocked)
	expect("still", keys("second"), nil)
	expect("forced", c.s.ForceUpdateUser(cryptUser, "third", ""), nil)
	expect("locked", keys("third"), common.ErrKeysLocked)
	c.deliver(cryptMailbox, 2)

	_, _, err = c.s.SetEncryption(cryptUser, "third", cryptUser, true)
	expect("on while locked", err, common.ErrKeysLocked)
	if _, _, err := c.s.SetEncryption(cryptUser, "third", cryptMailbox, false); err != nil {
		t.Fatal(err)
	}
	c.wait(cryptMailbox, func(m common.MailboxEncryption) bool {
		return m.State == common.EncryptionOpening && m.Waiting && m.Remaining == 2
	})
	expect("changed while locked", c.s.ChangeUser(cryptUser, "third", "fourth", ""), nil)
	_, err = c.s.RecoverKeys(cryptUser, "fourth", mailcrypt.NewRecoveryKey())
	expect("wrong recovery key", err, common.ErrWrongRecoveryKey)
	_, err = c.s.RecoverKeys(cryptUser, "third", recovery)
	expect("recovery with the wrong password", err, common.ErrWrongPassword)
	key, err = c.s.RecoverKeys(cryptUser, "fourth", strings.ToLower(recovery))
	expect("recovery", err, nil)
	expect("unlocked", keys("fourth"), nil)

	next, err := c.s.NewRecoveryKey(cryptUser, "fourth")
	expect("new recovery key", err, nil)
	_, err = c.s.RecoverKeys(cryptUser, "fourth", recovery)
	expect("void recovery key", err, common.ErrWrongRecoveryKey)
	_, err = c.s.RecoverKeys(cryptUser, "fourth", next)
	expect("next recovery key", err, nil)

	c.s.ResumeConversions(cryptUser, key)
	c.waitFor(cryptMailbox, common.EncryptionOff)
	c.checkStored()
	c.checkReadable(cryptMailbox, 2, nil)
	expect("no keys", c.s.UpdateUser(cryptUser, "fifth", ""), nil)
}

func TestEncryptionForbidden(t *testing.T) {
	t.Parallel()
	c := newCryptTest(t)
	c.set(cryptMailbox, true)
	c.waitFor(cryptMailbox, common.EncryptionOn)
	c.start(c.s.db, WithEncryptionForbidden(true))
	if _, _, err := c.s.SetEncryption(cryptUser, cryptPassword, cryptUser, true); !errors.Is(err, common.ErrEncryptionForbidden) {
		t.Errorf("turned on: %v", err)
	}
	c.deliver(cryptMailbox, 1)
	c.checkStored()
	if c.mails(cryptMailbox)[0].Sealed == nil {
		t.Error("the encrypted mailbox got a readable mail")
	}
	c.stop()
	c.set(cryptMailbox, false)
	if _, _, err := c.s.SetEncryption(cryptUser, cryptPassword, cryptMailbox, true); !errors.Is(err, common.ErrEncryptionForbidden) {
		t.Errorf("turned on again: %v", err)
	}
	c.start(c.s.db, WithEncryptionForbidden(true))
	key, err := c.s.OpenKeys(cryptUser, cryptPassword)
	if err != nil {
		t.Fatal(err)
	}
	c.s.ResumeConversions(cryptUser, key)
	c.waitFor(cryptMailbox, common.EncryptionOff)
	c.checkReadable(cryptMailbox, 1, nil)
}

// TestDamagedMail: one mail that can't be decrypted stops neither the others nor
// takes the key away.
func TestDamagedMail(t *testing.T) {
	t.Parallel()
	c := newCryptTest(t)
	for n := range 3 {
		c.deliver(cryptMailbox, n)
	}
	_, key := c.set(cryptMailbox, true)
	c.waitFor(cryptMailbox, common.EncryptionOn)
	// The second attachment: the first one is decrypted before the error.
	damaged := filepath.Join(c.dir, mailcrypt.FileName(c.mails(cryptMailbox)[0].Mail.Body.Attachments[1].Id, true))
	good, err := os.ReadFile(damaged)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(damaged, good[:len(good)-1], 0600); err != nil {
		t.Fatal(err)
	}
	c.set(cryptMailbox, false)
	c.wait(cryptMailbox, func(m common.MailboxEncryption) bool {
		return m.State == common.EncryptionOpening && m.Remaining == 1 && m.Failed == 1 && !m.Waiting
	})
	if err := os.WriteFile(damaged, good, 0600); err != nil {
		t.Fatal(err)
	}
	c.checkStored()
	c.checkReadable(cryptMailbox, 3, key)
	c.set(cryptMailbox, false) // "Try again"
	c.waitFor(cryptMailbox, common.EncryptionOff)
	c.checkStored()
	c.checkReadable(cryptMailbox, 3, nil)
}

// remove deletes a mail like the page: first it is moved to the trash.
func (c *cryptTest) remove(id string) error {
	if err := c.s.UpdateMail(cryptUser, id, &map[string]any{"trash": true}); err != nil {
		return err
	}
	return c.s.DeleteMail(cryptUser, id)
}

// Mails that are deleted while they are converted leave no files behind.
func TestDeleteDuringConversion(t *testing.T) {
	t.Parallel()
	c := newCryptTest(t)
	const count = 60
	for n := range count {
		c.deliver(cryptMailbox, n)
	}
	key := (*mailcrypt.AccountKey)(nil)
	left := count
	for _, on := range []bool{true, false} {
		_, key = c.set(cryptMailbox, on)
		// Both go through the mails in the same order, so they meet.
		for i, m := range c.mails(cryptMailbox) {
			if i%3 != 0 {
				continue
			}
			if err := c.remove(m.ID.Hex()); err != nil {
				t.Fatal(err)
			}
			left--
		}
		c.waitFor(cryptMailbox, map[bool]string{true: common.EncryptionOn, false: common.EncryptionOff}[on])
		c.checkStored()
		c.checkReadable(cryptMailbox, left, key)
	}
}

// Browsers get no text of an encrypted mail with a notification.
func TestNotificationOfEncryptedMail(t *testing.T) {
	t.Parallel()
	c := newCryptTest(t)
	c.set(cryptMailbox, true)
	c.waitFor(cryptMailbox, common.EncryptionOn)
	recorder := &recordingNotifier{}
	c.s.RegisterNotifier(recorder)
	c.deliver(cryptMailbox, 1)
	if len(recorder.newMails) != 1 {
		t.Fatalf("%d notifications", len(recorder.newMails))
	}
	m := recorder.newMails[0]
	if m.Mail.Header.Subject != "Subject 1" || m.Mail.GetBody().GetPlainText()+m.Mail.GetBody().GetRichText() != "" {
		t.Errorf("notification with %v", m.Mail)
	}
}

// Mails that are still encrypted need the same key when it is turned on again.
func TestTurnOnAgain(t *testing.T) {
	t.Parallel()
	c := newCryptTest(t)
	c.deliver(cryptMailbox, 1)
	_, key := c.set(cryptMailbox, true)
	c.waitFor(cryptMailbox, common.EncryptionOn)
	id := func() string {
		a, err := c.s.account(context.Background(), cryptUser)
		if err != nil || a.mailbox(cryptMailbox) < 0 {
			t.Fatalf("no key: %v", err)
		}
		return a.Keys.Mailboxes[a.mailbox(cryptMailbox)].ID
	}
	before := id()
	c.stop() // nothing is converted now
	c.set(cryptMailbox, false)
	c.deliver(cryptMailbox, 2)
	if s := c.state(cryptMailbox); s.State != common.EncryptionOpening || s.Remaining != 1 {
		t.Fatalf("%+v", s)
	}
	if recovery, _ := c.set(cryptMailbox, true); recovery != "" || id() != before {
		t.Errorf("recovery key %q, another key pair: %v", recovery, id() != before)
	}
	c.deliver(cryptMailbox, 3)
	c.start(c.s.db)
	c.waitFor(cryptMailbox, common.EncryptionOn)
	c.checkStored()
	c.checkReadable(cryptMailbox, 3, key)
}

func TestSealingFailures(t *testing.T) {
	t.Parallel()
	failed := func(n int) func(common.MailboxEncryption) bool {
		return func(m common.MailboxEncryption) bool { return m.State == common.EncryptionSealing && m.Failed == n }
	}
	t.Run("missing attachment", func(t *testing.T) { // it can't get worse
		t.Parallel()
		c := newCryptTest(t)
		c.deliver(cryptMailbox, 1)
		if err := os.Remove(filepath.Join(c.dir, c.mails(cryptMailbox)[0].Mail.Body.Attachments[0].Id)); err != nil {
			t.Fatal(err)
		}
		c.set(cryptMailbox, true)
		c.waitFor(cryptMailbox, common.EncryptionOn)
	})
	t.Run("files can't be written", func(t *testing.T) {
		t.Parallel()
		if os.Getuid() == 0 {
			t.Skip("root may write everything")
		}
		c := newCryptTest(t)
		c.deliver(cryptMailbox, 1)
		c.deliver(cryptMailbox, 2)
		if err := os.Chmod(c.dir, 0500); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(c.dir, 0700)
		_, key := c.set(cryptMailbox, true)
		c.wait(cryptMailbox, failed(2))
		if err := os.Chmod(c.dir, 0700); err != nil {
			t.Fatal(err)
		}
		c.checkStored()
		c.checkReadable(cryptMailbox, 2, nil)
		c.set(cryptMailbox, true) // "Try again"
		c.waitFor(cryptMailbox, common.EncryptionOn)
		c.checkStored()
		c.checkReadable(cryptMailbox, 2, key)
	})
	// It isn't on as long as a readable file is left.
	t.Run("readable file is left", func(t *testing.T) {
		t.Parallel()
		c := newCryptTest(t)
		c.deliver(cryptMailbox, 1)
		c.set(cryptMailbox, true)
		c.waitFor(cryptMailbox, common.EncryptionOn)
		c.stop()
		id := c.mails(cryptMailbox)[0].Mail.Body.Attachments[0].Id
		if err := os.Rename(filepath.Join(c.dir, mailcrypt.FileName(id, true)), filepath.Join(c.dir, mailcrypt.FileName(id, false))); err != nil {
			t.Fatal(err)
		}
		if _, err := c.s.usersCollection.UpdateOne(context.Background(), bson.M{"user": cryptUser},
			bson.M{"$set": bson.M{"keys.mailboxes.0.state": common.EncryptionSealing}}); err != nil {
			t.Fatal(err)
		}
		c.start(c.s.db)
		c.wait(cryptMailbox, failed(1))
	})
}

// The attachments were written for one state of the mailbox, and the mail may
// only be stored in this one.
func TestDeliverMailWithAnotherKey(t *testing.T) {
	t.Parallel()
	c := newCryptTest(t)
	c.stop()
	ctx := context.Background()
	deliver := func(id string, key *mailcrypt.MailboxKey) (*common.Mail, error) {
		m := &common.Mail{Header: &common.MailHeader{Subject: "Subject"}, Body: &common.MailBody{PlainText: secretText, RichText: secretHTML}}
		return m, c.s.DeliverMail(ctx, cryptMailbox, id, m, key)
	}
	refused := func(what string, key *mailcrypt.MailboxKey) {
		t.Helper()
		const id = "00000000000000000000000a"
		if _, err := deliver(id, key); !errors.Is(err, common.ErrKeyChanged) {
			t.Errorf("%s: %v", what, err)
		}
		if stored, err := c.s.HasMail(ctx, cryptMailbox, id); stored || err != nil {
			t.Errorf("%s: stored %v, %v", what, stored, err)
		}
	}
	other, err := mailcrypt.NewAccountKey().NewMailboxKey(cryptUser, cryptMailbox)
	if err != nil {
		t.Fatal(err)
	}
	refused("encrypted attachments, readable mailbox", &other)
	_, accountKey := c.set(cryptMailbox, true)
	refused("readable attachments, encrypted mailbox", nil)
	refused("another key pair", &other)

	key, err := c.s.DeliveryKey(ctx, cryptMailbox)
	if err != nil || key == nil {
		t.Fatalf("DeliveryKey = %v, %v", key, err)
	}
	const id = "00000000000000000000000b"
	m, err := deliver(id, key)
	if err != nil {
		t.Fatal(err)
	}
	if m.Body.PlainText != secretText || m.Body.RichText != secretHTML {
		t.Error("the mail of the caller was changed")
	}
	if stored, err := c.s.HasMail(ctx, cryptMailbox, id); !stored || err != nil {
		t.Errorf("HasMail = %v, %v", stored, err)
	}
	c.checkStored()
	if got, err := c.s.ReadMail(cryptUser, id, accountKey); err != nil || got.Mail.Body.PlainText != secretText || got.Mail.Body.RichText != secretHTML {
		t.Errorf("ReadMail: %v", err)
	}
}
