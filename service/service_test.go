/*
 * MIT License
 *
 * Copyright (c) 2025 Alexey Edelev <semlanik@gmail.com>
 *
 * This file is part of gostfix project https://git.semlanik.org/semlanik/gostfix
 */

package service

import (
	"testing"

	"google.golang.org/protobuf/proto"
)

func TestNanoServiceStatsProtoRoundTrip(t *testing.T) {
	orig := &NanoServiceStats{
		Name:   "SASL Server",
		Status: NanoServiceStatus_NanoServiceRunning,
		Error:  "",
		UpTime: 42,
	}

	raw, err := proto.Marshal(orig)
	if err != nil {
		t.Fatalf("proto.Marshal: %v", err)
	}

	var decoded NanoServiceStats
	if err := proto.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("proto.Unmarshal: %v", err)
	}

	if !proto.Equal(orig, &decoded) {
		t.Errorf("decoded stats differ: got %v, want %v", &decoded, orig)
	}
}
