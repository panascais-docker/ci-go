package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFingerprint(t *testing.T) {
	expected := "sha256:4a73850fde34aad40ff8649b93a66523a5fe744357a3931caea0f10609d0d930"
	if actual := fingerprint(map[string]string{"b": "2", "a": "1"}); actual != expected {
		t.Errorf("fingerprint() = %s, expected %s", actual, expected)
	}
}

func TestBaseFingerprint(t *testing.T) {
	sources := sources{
		basePins: configuration{"alpine": {"image": "docker.io/library/alpine:3.24", "digest": "sha256:a"}},
		lines: configuration{
			"1.9":  {"version": "1.9.7", "amd64": "sha256:x", "arm64": "sha256:y"},
			"1.27": {"version": "1.27.4", "amd64": "sha256:b", "arm64": "sha256:c"},
		},
		toolPins:   configuration{"gobuildcache": {"version": "1.9.0"}},
		dockerfile: "sha256:d",
		patches:    "sha256:p",
	}

	expected := fingerprint(map[string]string{
		"architecture":         "arm64",
		"base":                 "docker.io/library/alpine:3.24@sha256:a",
		"builder.version":      "1.27.4",
		"builder.amd64":        "sha256:b",
		"builder.arm64":        "sha256:c",
		"dockerfile":           "sha256:d",
		"patches":              "sha256:p",
		"gobuildcache.version": "1.9.0",
	})
	if actual := sources.baseFingerprint("alpine", "arm64"); actual != expected {
		t.Errorf("baseFingerprint(alpine, arm64) = %s, expected %s", actual, expected)
	}

	if sources.baseFingerprint("alpine", "amd64") == expected {
		t.Error("baseFingerprint(alpine, amd64) equals the arm64 fingerprint")
	}
}

func TestLineFingerprint(t *testing.T) {
	sources := sources{lines: configuration{"1.27": {"version": "1.27.4", "amd64": "sha256:f", "arm64": "sha256:g"}}, dockerfile: "sha256:d", smoke: "sha256:e"}

	expected := fingerprint(map[string]string{
		"version":    "1.27.4",
		"amd64":      "sha256:f",
		"arm64":      "sha256:g",
		"base.amd64": "sha256:a",
		"base.arm64": "sha256:b",
		"dockerfile": "sha256:d",
		"smoke":      "sha256:e",
	})
	if actual := sources.lineFingerprint("1.27", map[string]string{"amd64": "sha256:a", "arm64": "sha256:b"}); actual != expected {
		t.Errorf("lineFingerprint(1.27) = %s, expected %s", actual, expected)
	}
}

func TestDirectoryFingerprint(t *testing.T) {
	t.Chdir(t.TempDir())

	write := func(path, content string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("smoke/go.mod", "module smoke")
	write("smoke/cgo/main.go", "package main")

	before, err := directoryFingerprint("smoke")
	if err != nil {
		t.Fatal(err)
	}

	expected := fingerprint(map[string]string{
		"go.mod":      "sha256:ab1db0e783b473be38069b58e0f9283134b3b758856fc7b0caefdf2e21fcc22f",
		"cgo/main.go": "sha256:512843855fcc92a51c810b1b58e0731c01eac9a6a23c157bfa02aad71edffbe7",
	})
	if before != expected {
		t.Errorf("directoryFingerprint(smoke) = %s, expected %s", before, expected)
	}

	write("smoke/cgo/main.go", "package main\n\nfunc main() {}")
	if after, err := directoryFingerprint("smoke"); err != nil || after == before {
		t.Errorf("directoryFingerprint(smoke) after editing a source = %s, %v, expected a change", after, err)
	}
}
