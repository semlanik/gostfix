package wizard

import (
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// hostPort is where a port of the container is reachable, Address "" is every
// address of this machine.
type hostPort struct {
	Address string
	Port    int
}

func (p hostPort) String() string { return net.JoinHostPort(p.Address, strconv.Itoa(p.Port)) }

// publish returns the notation of compose for a port of the container.
func (p hostPort) publish(port string) string {
	if p.Address == "" {
		return strconv.Itoa(p.Port) + ":" + port
	}
	return p.String() + ":" + port
}

func (p hostPort) overlaps(other hostPort) bool {
	return p.Port == other.Port && (p.Address == "" || other.Address == "" || p.Address == other.Address)
}

// hostPorts returns the ports of the mail server and then the one of the web interface.
func (o Options) hostPorts() []hostPort {
	ports := []hostPort{{o.MailAddress, 25}}
	if !o.NoSubmission {
		ports = append(ports, hostPort{o.MailAddress, 587})
	}
	return append(ports, hostPort{o.WebAddress, o.WebPort})
}

// Tests replace them.
var (
	tryListen = func(p hostPort) error {
		l, err := net.Listen("tcp", p.String())
		if err != nil {
			return err
		}
		return l.Close()
	}
	// PortAnswers tells whether a server runs on this machine.
	PortAnswers = portAnswers
)

func portAnswers(port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// CheckPorts returns an error if another program has a port that o needs. Those
// of the present installation are free once it is stopped.
func CheckPorts(o Options, present *Options) error {
	var own []hostPort
	if present != nil {
		own = present.hostPorts()
	}
	for _, p := range o.hostPorts() {
		if slices.ContainsFunc(own, p.overlaps) || !errors.Is(tryListen(p), unix.EADDRINUSE) {
			continue
		}
		hint := "Stop it first, or choose another address"
		if p.Port == o.WebPort && o.WebAddress == "" {
			hint = "If it is a web server, choose that users reach the web interface through it"
		}
		return fmt.Errorf("another program uses port %d of this machine. %s", p.Port, hint)
	}
	return nil
}
