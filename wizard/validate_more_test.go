package wizard

import (
	"slices"
	"testing"
)

func TestOptionsValidate(t *testing.T) {
	external := func(o *Options) { o.Mongo = MongoOptions{Mode: MongoExternal, Host: "db.example.com", Port: 27017} }
	letsEncrypt := func(o *Options) {
		o.Cert = CertOptions{Mode: CertLetsEncrypt, Email: "admin@example.org", AgreeTOS: true}
	}
	for name, tc := range map[string]struct {
		change  func(*Options)
		wantErr bool
	}{
		"defaults":                    {func(o *Options) {}, false},
		"external":                    {external, false},
		"external with user":          {func(o *Options) { external(o); o.Mongo.User = "root"; o.Mongo.Password = "x" }, false},
		"letsencrypt":                 {letsEncrypt, false},
		"files":                       {func(o *Options) { o.Cert = CertOptions{Mode: CertFiles, CertFile: "/c", KeyFile: "/k"} }, false},
		"port 80 without letsencrypt": {func(o *Options) { o.WebPort = 80 }, false},
		"multiple with extra": {func(o *Options) {
			o.MailboxMode = MailboxMultiple
			o.User.ExtraEmails = []string{"info@example.com"}
		}, false},
		"existing user without password": {func(o *Options) { o.MarkUserCreated(); o.User.Password = "" }, false},

		// A repeated setup keeps the password file and doesn't know its content.
		"container without password": {func(o *Options) { o.Mongo.Password = "" }, false},
		"external user line":         {func(o *Options) { external(o); o.Mongo.User = "a\nb" }, true},
		"external password line":     {func(o *Options) { external(o); o.Mongo.User = "a"; o.Mongo.Password = "a\nb" }, true},
		"no certificate file":        {func(o *Options) { o.Cert = CertOptions{Mode: CertFiles, KeyFile: "/k"} }, true},

		"relative data dir": {func(o *Options) { o.DataDir = "data" }, true},
		"root data dir":     {func(o *Options) { o.DataDir = "/" }, true},
		"no source":         {func(o *Options) { o.SourceDir = "" }, true},
		"domain":            {func(o *Options) { o.Domain = "Example" }, true},
		"hostname":          {func(o *Options) { o.Hostname = "" }, true},
		"port 0":            {func(o *Options) { o.WebPort = 0 }, true},
		"port too big":      {func(o *Options) { o.WebPort = 65536 }, true},
		"smtp port":         {func(o *Options) { o.WebPort = 25 }, true},
		"submission port":   {func(o *Options) { o.WebPort = 587 }, true},
		"certificate of certbot needs no account": {func(o *Options) { o.Cert = CertOptions{Mode: CertLetsEncrypt, Name: "mail.example.com-0001"} }, false},
		"certificate name is a path":              {func(o *Options) { letsEncrypt(o); o.Cert.Name = "../x" }, true},
		"certificate name is a directory":         {func(o *Options) { letsEncrypt(o); o.Cert.Name = ".." }, true},
		"certificate name with a quote":           {func(o *Options) { letsEncrypt(o); o.Cert.Name = "a'b" }, true},
		"webroot":                                 {func(o *Options) { letsEncrypt(o); o.Cert.Webroot = "/var/www/html"; o.WebPort = 80 }, false},
		"relative webroot":                        {func(o *Options) { letsEncrypt(o); o.Cert.Webroot = "html" }, true},
		"webroot with a line":                     {func(o *Options) { letsEncrypt(o); o.Cert.Webroot = "/a\nb" }, true},
		"addresses":                               {func(o *Options) { o.WebAddress, o.MailAddress = "127.0.0.1", "2001:db8::1" }, false},
		"web address is a name":                   {func(o *Options) { o.WebAddress = "localhost" }, true},
		"web address is all":                      {func(o *Options) { o.WebAddress = "0.0.0.0" }, true},
		"mail address is all":                     {func(o *Options) { o.MailAddress = "::" }, true},
		"port 80 for certbot":                     {func(o *Options) { letsEncrypt(o); o.WebPort = 80 }, true},
		"mongo mode":                              {func(o *Options) { o.Mongo.Mode = "" }, true},
		"external host":                           {func(o *Options) { external(o); o.Mongo.Host = "mongodb://x" }, true},
		"external port":                           {func(o *Options) { external(o); o.Mongo.Port = 0 }, true},
		"password without user":                   {func(o *Options) { external(o); o.Mongo.Password = "x" }, true},
		"mongo password":                          {func(o *Options) { o.Mongo.Password = "a\nb" }, true},
		"mailbox mode":                            {func(o *Options) { o.MailboxMode = "many" }, true},
		"user of other domain":                    {func(o *Options) { o.User.Email = "alice@other.com" }, true},
		"full name":                               {func(o *Options) { o.User.FullName = "a\"b" }, true},
		"no user password":                        {func(o *Options) { o.User.Password = "" }, true},
		"extra in single mode":                    {func(o *Options) { o.User.ExtraEmails = []string{"info@example.com"} }, true},
		"extra is main": {func(o *Options) {
			o.MailboxMode = MailboxMultiple
			o.User.ExtraEmails = []string{o.User.Email}
		}, true},
		"extra of other domain": {func(o *Options) {
			o.MailboxMode = MailboxMultiple
			o.User.ExtraEmails = []string{"info@other.com"}
		}, true},
		"cert mode":        {func(o *Options) { o.Cert.Mode = "" }, true},
		"terms not agreed": {func(o *Options) { letsEncrypt(o); o.Cert.AgreeTOS = false }, true},
		"no contact":       {func(o *Options) { letsEncrypt(o); o.Cert.Email = "" }, true},
		"no key file":      {func(o *Options) { o.Cert = CertOptions{Mode: CertFiles, CertFile: "/c"} }, true},
	} {
		t.Run(name, func(t *testing.T) {
			o := testOptions(t)
			tc.change(&o)
			checkErr(t, name, o.Validate(), tc.wantErr)
		})
	}

	o := testOptions(t)
	o.Domain, o.WebPort = "", 0
	joined, ok := o.Validate().(interface{ Unwrap() []error })
	if !ok || len(joined.Unwrap()) < 2 {
		t.Errorf("not all problems are reported: %v", o.Validate())
	}
}

func TestParseEmailList(t *testing.T) {
	got := ParseEmailList(" a@x.org, b@x.org\n\tc@x.org,,a@x.org ")
	if want := []string{"a@x.org", "b@x.org", "c@x.org"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := ParseEmailList(" , \n"); got != nil {
		t.Errorf("empty list = %#v, want nil", got)
	}
}

func TestParsePort(t *testing.T) {
	for s, want := range map[string]int{"1": 1, " 443 ": 443, "65535": 65535} {
		if got, err := ParsePort(s); err != nil || got != want {
			t.Errorf("ParsePort(%q) = %d, %v", s, got, err)
		}
	}
	for _, s := range []string{"", "0", "-1", "65536", "http", "4 3"} {
		_, err := ParsePort(s)
		checkErr(t, s, err, true)
	}
}
