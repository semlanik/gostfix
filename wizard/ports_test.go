package wizard

import (
	"errors"
	"net"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestPortsOfOptions(t *testing.T) {
	o := testOptions(t)
	assertEqual(t, "all addresses", o.hostPorts(), []hostPort{{"", 25}, {"", 587}, {"", 443}})
	o.WebAddress, o.WebPort, o.MailAddress, o.NoSubmission = "127.0.0.1", 65200, "192.0.2.1", true
	assertEqual(t, "behind a web server", o.hostPorts(), []hostPort{{"192.0.2.1", 25}, {"127.0.0.1", 65200}})
}

func TestPortsOverlap(t *testing.T) {
	for _, tt := range []struct {
		a, b hostPort
		want bool
	}{
		{hostPort{"", 25}, hostPort{"", 25}, true},
		{hostPort{"", 25}, hostPort{"192.0.2.1", 25}, true},
		{hostPort{"192.0.2.1", 25}, hostPort{"", 25}, true},
		{hostPort{"192.0.2.1", 25}, hostPort{"192.0.2.2", 25}, false},
		{hostPort{"", 25}, hostPort{"", 587}, false},
	} {
		if got := tt.a.overlaps(tt.b); got != tt.want {
			t.Errorf("%v overlaps %v = %v", tt.a, tt.b, got)
		}
	}
}

// listening makes the check see only these ports as taken.
func listening(t *testing.T, ports ...hostPort) {
	t.Helper()
	old := tryListen
	t.Cleanup(func() { tryListen = old })
	tryListen = func(p hostPort) error {
		for _, taken := range ports {
			if p.overlaps(taken) {
				return &net.OpError{Op: "listen", Err: unix.EADDRINUSE}
			}
		}
		return &net.OpError{Op: "listen", Err: unix.EACCES} // as for a user
	}
}

func TestCheckPorts(t *testing.T) {
	o := testOptions(t)
	listening(t)
	if err := CheckPorts(o, nil); err != nil {
		t.Errorf("without permission nothing is known: %v", err)
	}
	listening(t, hostPort{"", 443})
	if err := CheckPorts(o, nil); err == nil || !strings.Contains(err.Error(), "443") || !strings.Contains(err.Error(), "web server") {
		t.Errorf("a web server runs: %v", err)
	}
	if err := CheckPorts(o, &o); err != nil {
		t.Errorf("the port belongs to the present installation: %v", err)
	}
	moved := o
	moved.WebAddress = "127.0.0.1"
	if err := CheckPorts(moved, &o); err != nil {
		t.Errorf("the present installation has this port on all addresses: %v", err)
	}
	moved.WebPort = 8443
	if err := CheckPorts(o, &moved); err == nil {
		t.Error("the present installation has another port")
	}
	listening(t, hostPort{"", 25})
	if err := CheckPorts(o, nil); err == nil || !strings.Contains(err.Error(), "25") || strings.Contains(err.Error(), "web server") {
		t.Errorf("another mail server runs: %v", err)
	}
}

func TestPortsTryListen(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := hostPort{"127.0.0.1", l.Addr().(*net.TCPAddr).Port}
	if err := tryListen(p); !errors.Is(err, unix.EADDRINUSE) {
		t.Errorf("taken port: %v", err)
	}
	if !portAnswers(p.Port) {
		t.Error("nothing answers")
	}
	l.Close()
	if err := tryListen(p); err != nil {
		t.Errorf("free port: %v", err)
	}
	if portAnswers(p.Port) {
		t.Error("something answers")
	}
}
