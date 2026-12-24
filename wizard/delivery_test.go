package wizard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/go-ini/ini.v1"
)

func deliveryOptions(t *testing.T, mode DeliveryMode) Options {
	t.Helper()
	o := testOptions(t)
	o.Delivery = mode
	return o
}

func rendered(t *testing.T, render func(Options) ([]byte, error), o Options) (*ini.Section, []byte) {
	t.Helper()
	data, err := render(o)
	if err != nil {
		t.Fatal(err)
	}
	file, err := ini.Load(data)
	if err != nil {
		t.Fatal(err)
	}
	return file.Section(""), data
}

func TestRenderDelivery(t *testing.T) {
	for mode, transport := range map[DeliveryMode]string{DeliveryLMTP: "lmtp:inet:127.0.0.1:65202", DeliveryFile: "gostfix:"} {
		o := deliveryOptions(t, mode)
		main, _ := rendered(t, RenderMainIni, o)
		for _, key := range []string{"mail_delivery", "lmtp_port", "sasl_port"} {
			if main.HasKey(key) {
				t.Errorf("%s: main.ini repeats %s from main.cf", mode, key)
			}
		}
		cf, _ := rendered(t, RenderPostfixMain, o)
		for key, want := range map[string]string{
			"virtual_transport":                   transport,
			"gostfix_destination_recipient_limit": "1",
			"lmtp_line_length_limit":              "0", // postfix would break long lines
			"lmtp_destination_concurrency_limit":  "2", // a message is held in memory
			"minimal_backoff_time":                "60s",
			"queue_run_delay":                     "60s",
		} {
			if got := cf.Key(key).String(); got != want {
				t.Errorf("%s: %s = %q, want %q", mode, key, got, want)
			}
		}
	}
	if DefaultOptions().Delivery != DeliveryLMTP {
		t.Error("new installations write mailbox files")
	}
}

func TestValidateDelivery(t *testing.T) {
	for mode, ok := range map[DeliveryMode]bool{DeliveryLMTP: true, DeliveryFile: true, "": false, "imap": false} {
		if err := deliveryOptions(t, mode).Validate(); (err == nil) != ok {
			t.Errorf("%q: %v", mode, err)
		}
	}
}

func TestSummaryShowsDelivery(t *testing.T) {
	lmtp, file := deliveryOptions(t, DeliveryLMTP).Summary(), deliveryOptions(t, DeliveryFile).Summary()
	if !strings.Contains(lmtp, "LMTP") || strings.Contains(file, "LMTP") || !strings.Contains(file, "mailbox files") {
		t.Errorf("summaries:\n%s\n%s", lmtp, file)
	}
}

// main.cf is the only place that has the delivery.
func TestStateHasNoDelivery(t *testing.T) {
	for _, mode := range []DeliveryMode{DeliveryLMTP, DeliveryFile} {
		o := deliveryOptions(t, mode)
		install(t, o)
		if err := SaveState(o.DataDir, o); err != nil {
			t.Fatal(err)
		}
		state, err := os.ReadFile(filepath.Join(o.DataDir, stateFile))
		if err != nil || strings.Contains(string(state), "delivery") {
			t.Errorf("state: %s, %v", state, err)
		}
		if loaded, err := LoadState(o.DataDir); err != nil || loaded.Delivery != mode {
			t.Errorf("loaded %q, %v, want %q", loaded.Delivery, err, mode)
		}
	}
}

// A change by hand counts for the next run of the wizard.
func TestStateAfterChangeOfPostfix(t *testing.T) {
	o := deliveryOptions(t, DeliveryFile)
	install(t, o)
	if err := SaveState(o.DataDir, o); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(o.DataDir, "config", "main.cf")
	replaceInFile(t, path, "virtual_transport = gostfix:", "virtual_transport = lmtp:inet:127.0.0.1:65202")
	if loaded, err := LoadState(o.DataDir); err != nil || loaded.Delivery != DeliveryLMTP {
		t.Errorf("loaded %q, %v", loaded.Delivery, err)
	}
	remove(t, path)
	if loaded, err := LoadState(o.DataDir); err != nil || loaded.Delivery != DefaultOptions().Delivery {
		t.Errorf("without main.cf: loaded %q, %v", loaded.Delivery, err)
	}
}

func TestRecoverDelivery(t *testing.T) {
	for _, tt := range []struct {
		name string
		mode DeliveryMode // of the installation
		edit func(t *testing.T, config string)
		want DeliveryMode
	}{
		{"lmtp", DeliveryLMTP, func(*testing.T, string) {}, DeliveryLMTP},
		{"file", DeliveryFile, func(*testing.T, string) {}, DeliveryFile},
		{"without main.ini", DeliveryFile, func(t *testing.T, dir string) { remove(t, filepath.Join(dir, "main.ini")) }, DeliveryFile},
		{"without main.cf", DeliveryFile, func(t *testing.T, dir string) { remove(t, filepath.Join(dir, "main.cf")) }, DefaultOptions().Delivery},
	} {
		t.Run(tt.name, func(t *testing.T) {
			o := deliveryOptions(t, tt.mode)
			install(t, o)
			tt.edit(t, filepath.Join(o.DataDir, "config"))
			if got := RecoverOptions(o.DataDir).Delivery; got != tt.want {
				t.Errorf("recovered %q, want %q", got, tt.want)
			}
		})
	}
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// gostfix and postfix understand such a file, so the wizard must not replace it.
func TestCheckMainCFWithContinuedLines(t *testing.T) {
	_, want := rendered(t, RenderPostfixMain, deliveryOptions(t, DeliveryLMTP))
	got := strings.Replace(string(want), "mynetworks = 127.0.0.0/8\n", "mynetworks = 127.0.0.0/8\n  [::1]/128\n", 1)
	got = strings.Replace(got, "virtual_transport = ", "virtual_transport =\n  ", 1)
	if got == string(want) {
		t.Fatal("nothing was changed")
	}
	if err := checkMainCF([]byte(got), want); err != nil {
		t.Error(err)
	}
	if err := checkMainCF([]byte(strings.Replace(got, ":65202", ":7000", 1)), want); err == nil || !strings.Contains(err.Error(), "virtual_transport") {
		t.Errorf("other transport: %v", err)
	}
}
