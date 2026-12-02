// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package config

import (
	"strings"
	"testing"

	"enclave/internal/model"
)

func TestValidateAndNormalizeCallbackPortsDefaults(t *testing.T) {
	profile := model.Profile{
		Name:          "theia",
		CallbackPorts: []model.CallbackPortConfig{{Port: 1455, PortEnv: " "}},
	}
	if err := validateAndNormalizeCallbackPorts(&profile); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := profile.CallbackPorts[0]
	if got.OnConflict != model.CallbackPortConflictSkip || got.Label != "theia" || got.PortEnv != "" {
		t.Fatalf("defaults not applied: %+v", got)
	}
}

func TestValidateAndNormalizeCallbackPortsRejectsInvalidEntries(t *testing.T) {
	tests := []struct {
		name  string
		ports []model.CallbackPortConfig
		want  string
	}{
		{name: "port out of range", ports: []model.CallbackPortConfig{{Port: 0}}, want: "out of range"},
		{name: "duplicate port", ports: []model.CallbackPortConfig{{Port: 1455}, {Port: 1455}}, want: "declared twice"},
		{name: "unknown conflict mode", ports: []model.CallbackPortConfig{{Port: 1455, OnConflict: "fail"}}, want: "invalid onConflict"},
		{name: "nextFree without portEnv", ports: []model.CallbackPortConfig{{Port: 28932, OnConflict: model.CallbackPortConflictNextFree}}, want: "requires portEnv"},
		{name: "invalid portEnv", ports: []model.CallbackPortConfig{{Port: 28932, PortEnv: "1BAD"}}, want: "invalid portEnv"},
		{name: "reserved portEnv", ports: []model.CallbackPortConfig{{Port: 28932, PortEnv: model.EnvPrefix + "PORT"}}, want: "reserved"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			profile := model.Profile{Name: "tool", CallbackPorts: tt.ports}
			err := validateAndNormalizeCallbackPorts(&profile)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("expected error containing %q, got %v", tt.want, err)
			}
		})
	}
}

func TestSpecToProfileMapsCallbackPorts(t *testing.T) {
	doc, err := decodeSpecDocument([]byte(`schemaVersion: "1"
kind: sandbox
name: demo
sandbox:
  callbackPorts:
    - port: 28932
      label: MCP sign-in
      onConflict: nextFree
      portEnv: DEMO_CALLBACK_PORT
`), "spec.yaml")
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	got := specToProfile(doc).CallbackPorts
	want := model.CallbackPortConfig{Port: 28932, Label: "MCP sign-in", OnConflict: model.CallbackPortConflictNextFree, PortEnv: "DEMO_CALLBACK_PORT"}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("callback ports = %+v, want [%+v]", got, want)
	}
	if summary := summarizeSpecDocument(doc); len(summary.CallbackPorts) != 1 || summary.CallbackPorts[0] != 28932 {
		t.Fatalf("summary callback ports = %v", summary.CallbackPorts)
	}
}
