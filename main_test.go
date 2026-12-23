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
	"encoding/json"
	"sync"
	"testing"
	"time"

	"gostfix/common"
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

func TestVersionOption(t *testing.T) {
	var out bytes.Buffer
	if _, done, err := parseArgs([]string{"-version"}, &out); !done || err != nil {
		t.Errorf("done = %v, err = %v", done, err)
	}
	if want := "gostfix " + common.ThisBuild().String() + ", data format 1\n"; out.String() != want {
		t.Errorf("output %q, want %q", out.String(), want)
	}
	out.Reset()
	var b common.Build
	if _, done, err := parseArgs([]string{"-version", "-json"}, &out); !done || err != nil || json.Unmarshal(out.Bytes(), &b) != nil || b != common.ThisBuild() {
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
