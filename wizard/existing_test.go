package wizard

import (
	"context"
	"strings"
	"testing"
)

func TestAskAction(t *testing.T) {
	broken := Inspection{StateOK: true, Problems: []Problem{{"queue", "missing"}}}
	for _, tt := range []struct {
		inspection Inspection
		answer     string
		want       Action
	}{
		{broken, "", ActionKeep},
		{broken, "1", ActionKeep},
		{broken, "2", ActionRestore},
		{broken, "3", ActionChange},
		{broken, "4", ActionClean},
		{Inspection{StateOK: true}, "2", ActionChange},
		{Inspection{StateOK: true, Blocked: "x", Problems: broken.Problems}, "2", ActionClean},
		{Inspection{StateOK: true, Locked: "x"}, "", ActionKeep},
	} {
		fio, out := answers(tt.answer)
		got, err := AskAction(context.Background(), fio, tt.inspection)
		if err != nil || got != tt.want {
			t.Errorf("answer %q for %+v = %v, %v, want %v\n%s", tt.answer, tt.inspection, got, err, tt.want, out)
		}
	}
}

func TestAskMissing(t *testing.T) {
	fio, out := answers()
	o := testOptions(t)
	if err := AskMissing(context.Background(), fio, &recordingRunner{}, &o, Missing{}); err != nil || out.Len() != 0 {
		t.Errorf("nothing is missing, but: %v\n%s", err, out)
	}

	cert, key := writeTestPair(t, "mail.example.com", "example.com", testClock())
	o.User.Password, o.Mongo.Password = "", ""
	fio, out = answers("new-password", "new-password", "mongo-secret", cert, key)
	if err := AskMissing(context.Background(), fio, &recordingRunner{}, &o, Missing{UserPassword: true, MongoPassword: true, Certificate: true}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if o.User.Password != "new-password" || o.Mongo.Password != "mongo-secret" || o.Cert.CertFile != cert || o.Cert.KeyFile != key {
		t.Errorf("%+v", o)
	}
	if strings.Contains(out.String(), "mail domain") {
		t.Errorf("asks too much:\n%s", out)
	}
}
