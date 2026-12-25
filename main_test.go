/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"gostfix/config"
	"gostfix/internal/build"
	"gostfix/lmtp"
	"gostfix/service"
)

type fakeService struct {
	name    string
	started chan struct{}
	stopCh  chan struct{}
	once    sync.Once
	errMsg  string
}

func newFakeService(name, errMsg string) *fakeService {
	return &fakeService{
		name:    name,
		started: make(chan struct{}),
		stopCh:  make(chan struct{}),
		errMsg:  errMsg,
	}
}

func (f *fakeService) ServiceName() string { return f.name }

func (f *fakeService) Run() {
	close(f.started)
	<-f.stopCh
}

func (f *fakeService) Stop() {
	f.once.Do(func() {
		close(f.stopCh)
	})
}

func (f *fakeService) Error() string { return f.errMsg }

func TestGostfixEngineLifecycle(t *testing.T) {
	svc1 := newFakeService("svc-ok", "")
	svc2 := newFakeService("svc-err", "boom")

	engine := NewGostfixEngineWithServices(svc1, svc2)

	stopCh := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		engine.RunUntil(stopCh)
	}()

	<-svc1.started
	<-svc2.started

	// Give status updates a brief moment and verify both are running
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		stats := engine.ReadStats()
		if len(stats) == 2 &&
			stats[0].Status == service.NanoServiceStatus_NanoServiceRunning &&
			stats[1].Status == service.NanoServiceStatus_NanoServiceRunning {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	stats := engine.ReadStats()
	if len(stats) != 2 {
		t.Fatalf("len(ReadStats) = %d, want 2", len(stats))
	}
	if stats[0].Status != service.NanoServiceStatus_NanoServiceRunning || stats[1].Status != service.NanoServiceStatus_NanoServiceRunning {
		t.Fatalf("expected both services running, got %v", stats)
	}

	close(stopCh)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("engine did not shut down in time")
	}

	finalStats := engine.ReadStats()
	if finalStats[0].Status != service.NanoServiceStatus_NanoServiceStopped {
		t.Errorf("svc1 final status = %v, want Stopped", finalStats[0].Status)
	}
	if finalStats[1].Status != service.NanoServiceStatus_NanoServiceError || finalStats[1].Error != "boom" {
		t.Errorf("svc2 final status = %v (err=%q), want Error(boom)", finalStats[1].Status, finalStats[1].Error)
	}
}

func TestLMTPOnlyInside(t *testing.T) {
	cfg := &config.GostfixConfig{LMTPPort: "0", AttachmentsPath: t.TempDir()}
	receivers, err := newReceivers(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	server := receivers[1].(*lmtp.Server)
	done := make(chan struct{})
	go func() { defer close(done); server.Run() }()
	for deadline := time.Now().Add(3 * time.Second); server.Addr() == "" && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	if !strings.HasPrefix(server.Addr(), "127.0.0.1:") {
		t.Errorf("the server listens on %q", server.Addr())
	}
	server.Stop()
	<-done
}

type slowService struct{ *fakeService }

func (s slowService) Stop() {
	time.Sleep(300 * time.Millisecond)
	s.fakeService.Stop()
}

// The web server can't open its port, for example.
func TestServiceThatEndsStopsAll(t *testing.T) {
	for errMsg, want := range map[string]string{"port in use": "web: port in use", "": "web stopped"} {
		other, web := newFakeService("other", ""), newFakeService("web", errMsg)
		cleaned := false
		engine := NewGostfixEngineWithServices(other, web)
		engine.cleanup = func() { cleaned = true }
		result := make(chan error, 1)
		go func() { result <- engine.RunUntil(make(chan struct{})) }()
		<-other.started
		<-web.started
		web.Stop() // ends without the engine
		select {
		case err := <-result:
			if err == nil || err.Error() != want || !cleaned {
				t.Errorf("err = %v, want %q, cleaned %v", err, want, cleaned)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("the engine runs without the service")
		}
	}

	stop := make(chan struct{})
	close(stop)
	if err := NewGostfixEngineWithServices(newFakeService("a", "")).RunUntil(stop); err != nil {
		t.Errorf("a normal end: %v", err)
	}
}

// Docker kills the container 10 s after the signal, however many services wait
// for something.
func TestServicesStopTogether(t *testing.T) {
	var services []service.NanoService
	for _, name := range []string{"a", "b", "c", "d"} {
		services = append(services, slowService{newFakeService(name, "")})
	}
	stop := make(chan struct{})
	close(stop)
	began := time.Now()
	NewGostfixEngineWithServices(services...).RunUntil(stop)
	if took := time.Since(began); took > 900*time.Millisecond {
		t.Errorf("the end took %v", took)
	}
}

// Building an index can take long, neither start nor stop may wait for it.
func TestBackgroundWork(t *testing.T) {
	svc := newFakeService("a", "")
	engine := NewGostfixEngineWithServices(svc)
	cancelled, release, stop, done := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	engine.background = func(ctx context.Context) {
		<-ctx.Done()
		close(cancelled)
		<-release
	}
	go func() {
		engine.RunUntil(stop)
		close(done)
	}()
	wait := func(what string, c <-chan struct{}) {
		t.Helper()
		select {
		case <-c:
		case <-time.After(5 * time.Second):
			t.Fatalf("not %s", what)
		}
	}
	wait("started", svc.started)
	close(stop)
	wait("cancelled", cancelled)
	select {
	case <-done:
		t.Error("the engine didn't wait for the end of the work")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	wait("stopped", done)
}

func TestEnsureIndexesLog(t *testing.T) {
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	fail := func(context.Context) error { return errors.New("no index") }

	ctx, cancel := context.WithCancel(context.Background())
	ensureIndexes(ctx, fail)
	if !strings.Contains(out.String(), "no index") {
		t.Errorf("log = %q", out.String())
	}
	out.Reset()
	cancel()
	ensureIndexes(ctx, fail)
	if out.Len() != 0 {
		t.Errorf("a normal stop is logged: %q", out.String())
	}
}

func TestReceivers(t *testing.T) {
	names := func(lmtpPort string) string {
		cfg := &config.GostfixConfig{LMTPPort: lmtpPort, MyDomain: "example.com", AttachmentsPath: t.TempDir()}
		receivers, err := newReceivers(cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, s := range receivers {
			names = append(names, s.ServiceName())
		}
		for _, r := range receivers {
			r.Stop() // Run only releases what it has then
			r.Run()
		}
		return strings.Join(names, ", ")
	}
	if got := names(""); got != "Mail Scanner" {
		t.Errorf("file: %s", got)
	}
	// Without the importer mail would be left in files, a scanner would create them.
	if got := names("0"); got != "Mailbox Importer, LMTP Server" {
		t.Errorf("lmtp: %s", got)
	}
}

func TestVersionOption(t *testing.T) {
	var out bytes.Buffer
	if _, done, err := parseArgs([]string{"-version"}, &out); !done || err != nil {
		t.Errorf("done = %v, err = %v", done, err)
	}
	if want := "gostfix " + build.ThisBuild().String() + fmt.Sprintf(", data format %d\n", build.DataFormat); out.String() != want {
		t.Errorf("output %q, want %q", out.String(), want)
	}
	out.Reset()
	var b build.Build
	if _, done, err := parseArgs([]string{"-version", "-json"}, &out); !done || err != nil || json.Unmarshal(out.Bytes(), &b) != nil || b != build.ThisBuild() {
		t.Errorf("done = %v, err = %v, output %q", done, err, out.String())
	}

	out.Reset()
	if profile, done, err := parseArgs(nil, &out); profile || done || err != nil || out.Len() != 0 {
		t.Errorf("without options: %v, %v, %v, %q", profile, done, err, out.String())
	}
	if profile, done, err := parseArgs([]string{"-profile"}, &out); !profile || done || err != nil {
		t.Errorf("-profile: %v, %v, %v", profile, done, err)
	}
	for _, args := range [][]string{{"-json"}, {"-nothing"}} {
		if _, done, err := parseArgs(args, &out); err == nil || done {
			t.Errorf("%q: %v, %v", args, done, err)
		}
	}
}
